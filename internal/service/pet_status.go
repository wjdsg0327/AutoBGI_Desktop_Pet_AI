package service

import (
	"context"
	"strings"
	"time"

	"autobgi-pet/internal/autobgi"
)

// PetDetailResult 仅供本次桌宠交互使用，状态与截图可独立成功，不写入应用快照。
type PetDetailResult struct {
	Text              string
	StatusOK          bool
	JPEG              []byte
	ScreenshotFailed  bool
	ScreenshotPending bool
}

// 截图最多等待三秒，完成后的两秒内复用预览，避免连续点击反复触发远端全屏采集。
const petScreenshotTimeout = 3 * time.Second
const petScreenshotReuse = 2 * time.Second

// petScreenshotRequest 的结果在关闭 done 前写入，读取方等到完成后只读共享字节。
type petScreenshotRequest struct {
	client    *autobgi.Client
	epoch     uint64
	done      chan struct{}
	expiresAt time.Time
	jpeg      []byte
	failed    bool
}

// petScreenshotLocked 只在连接生命周期中保留一个请求，单次点击取消不会重新启动同一张截图。
func (s *Service) petScreenshotLocked(client *autobgi.Client) *petScreenshotRequest {
	request := s.petScreenshot
	if request != nil && request.client == client && request.epoch == s.snapshotEpoch &&
		(request.expiresAt.IsZero() || time.Now().Before(request.expiresAt)) {
		return request
	}
	request = &petScreenshotRequest{client: client, epoch: s.snapshotEpoch, done: make(chan struct{})}
	s.petScreenshot = request
	ctx, cancel := context.WithTimeout(s.snapshotContext, petScreenshotTimeout)
	s.wg.Go(func() {
		defer cancel()
		data, err := client.ReadDesktopScreenshot(ctx)
		s.mu.Lock()
		request.jpeg, request.failed = data, err != nil
		request.expiresAt = time.Now().Add(petScreenshotReuse)
		close(request.done)
		s.mu.Unlock()
	})
	return request
}

// GetPetDetailState 仅复制详情所需的连接、策略和即时提醒，取图不再序列化整份日志与历史。
func (s *Service) GetPetDetailState() AppState {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := AppState{ActiveProfileID: s.config.ActiveProfileID, Connection: s.state.Connection,
		Preferences: s.config.Preferences, Notifications: append([]Notification(nil), s.state.Notifications...)}
	if s.state.Connection.RetryAt != nil {
		retryAt := *s.state.Connection.RetryAt
		state.Connection.RetryAt = &retryAt
	}
	if caps := s.state.Capabilities; caps != nil && caps.InstanceID != nil {
		instanceID := *caps.InstanceID
		state.Capabilities = &autobgi.Capabilities{InstanceID: &instanceID}
	} else if snapshot := s.state.Snapshot; snapshot != nil && snapshot.ServerInstanceID != nil {
		instanceID := *snapshot.ServerInstanceID
		state.Snapshot = &autobgi.Snapshot{ProfileID: snapshot.ProfileID, ServerInstanceID: &instanceID}
	}
	return state
}

// QueryPetDetail 先交付运行状态，再补齐截图；重复查看共享截图，但各自的状态查询仍可取消。
func (s *Service) QueryPetDetail(clickCtx context.Context, expectedGeneration uint64, publishStatus func(PetDetailResult)) PetDetailResult {
	s.mu.Lock()
	if clickCtx.Err() != nil {
		s.mu.Unlock()
		return PetDetailResult{}
	}
	// 异步查询启动前可能已切换实例，此时不能向新实例发送任何请求。
	if s.state.Connection.Generation != expectedGeneration {
		s.mu.Unlock()
		return PetDetailResult{Text: "连接已变化，请重新点击查看"}
	}
	if s.closed || s.paused || s.client == nil || s.connectionCtx == nil || s.connectionCtx.Err() != nil {
		s.mu.Unlock()
		return PetDetailResult{Text: "请先连接 ABGI"}
	}
	client, profileID, epoch := s.client, s.state.Connection.ProfileID, s.snapshotEpoch
	if s.snapshotContext == nil {
		s.snapshotContext, s.snapshotCancel = context.WithCancel(s.connectionCtx)
	}
	ctx, cancel := context.WithTimeout(s.snapshotContext, 10*time.Second)
	screenshot := s.petScreenshotLocked(client)
	s.wg.Add(1)
	s.mu.Unlock()
	defer cancel()
	defer s.wg.Done()

	// 连续点击或窗口关闭时取消这次请求；应用断开、暂停或退出会通过父上下文一并取消。
	if clickCtx.Err() != nil {
		return PetDetailResult{}
	}
	stopWatchingClick := context.AfterFunc(clickCtx, cancel)
	defer stopWatchingClick()

	// 状态完成即可展示，截图较慢时不阻塞用户读取运行信息。
	var result PetDetailResult
	snapshot, err := client.ReadLegacySnapshot(ctx)
	if clickCtx.Err() != nil {
		return PetDetailResult{}
	}

	// 请求超时属于查询失败，只有连接本身失效才提示连接变化。
	s.mu.Lock()
	current := !s.paused && s.currentLocked(expectedGeneration, profileID) && s.snapshotEpoch == epoch && s.client == client && s.connectionCtx != nil && s.connectionCtx.Err() == nil && s.snapshotContext != nil && s.snapshotContext.Err() == nil
	s.mu.Unlock()
	if !current {
		return PetDetailResult{Text: "连接已变化，请重新点击查看"}
	}
	if err != nil {
		result.Text = "获取 BGI 运行情况失败，请检查 ABGI 连接"
	} else {
		result.Text, result.StatusOK = formatBGIStatus(snapshot), true
	}
	select {
	case <-screenshot.done:
	default:
		if publishStatus != nil {
			loading := result
			loading.ScreenshotPending = true
			publishStatus(loading)
		}
		// 独立点击立即退出；状态查询超时仍保留失败提示和已完成的截图。
		select {
		case <-clickCtx.Done():
			return PetDetailResult{}
		case <-ctx.Done():
		case <-screenshot.done:
		}
	}
	if clickCtx.Err() != nil {
		return PetDetailResult{}
	}
	s.mu.Lock()
	current = !s.paused && s.currentLocked(expectedGeneration, profileID) && s.snapshotEpoch == epoch && s.client == client && s.connectionCtx != nil && s.connectionCtx.Err() == nil && s.snapshotContext != nil && s.snapshotContext.Err() == nil
	s.mu.Unlock()
	if !current {
		return PetDetailResult{Text: "连接已变化，请重新点击查看"}
	}
	select {
	case <-screenshot.done:
		result.JPEG, result.ScreenshotFailed = screenshot.jpeg, screenshot.failed
	default:
		result.ScreenshotFailed = true
	}
	return result
}

// formatBGIStatus 保留服务端最近记录的语义，不把进程存在当作任务正在执行。
func formatBGIStatus(snapshot autobgi.Snapshot) string {
	var lines []string
	// 这些字段可能来自上一次任务，因此统一标注为最近记录。
	appendValue := func(label string, value *string) {
		if value == nil {
			return
		}
		text := strings.TrimSpace(*value)
		if text == "" || text == "[]" {
			return
		}
		lines = append(lines, label+"："+text)
	}
	appendValue("最近配置组", snapshot.Task.GroupName)
	appendValue("最近路线", snapshot.Task.RouteName)
	appendValue("最近脚本", snapshot.Task.ScriptName)
	appendValue("最近进度", snapshot.Task.ProgressText)
	// 日志中的脚本进度可能已有相同含义的前缀，避免重复显示。
	scriptProgress := snapshot.Task.ScriptProgressText
	if scriptProgress != nil {
		value := strings.TrimSpace(*scriptProgress)
		value = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(value, "当前进度："), "当前进度:"))
		scriptProgress = &value
	}
	appendValue("最近脚本进度", scriptProgress)
	// 零时间意味着服务端尚无有效运行记录，不展示虚假的耗时或预计时间。
	if snapshot.Task.ETAText != nil {
		for _, line := range strings.Split(*snapshot.Task.ETAText, "\n") {
			line = strings.TrimSpace(line)
			if line != "" && !strings.Contains(line, "0001-01-01") && line != "【时间：】" && line != "【时长：】" && line != "【已经运行：】" && line != "【预计：】" {
				lines = append(lines, line)
			}
		}
	}
	if len(lines) == 0 {
		return "暂无运行记录"
	}
	return strings.Join(lines, "\n")
}
