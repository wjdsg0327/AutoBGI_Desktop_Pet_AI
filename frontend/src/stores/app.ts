import { computed, ref } from 'vue'
import { defineStore } from 'pinia'
import { api, desktop, isNative, listen, type AppState, type ProfileInput, type NativePresentation } from '../bridge'

// 各窗口按用途订阅宿主状态，气泡只接收展示信息，不通过前端计时器重复轮询接口。
export const useAppStore = defineStore('app', () => {
  const state = ref<AppState | null>(null)
  const error = ref('')
  const nativeWarning = ref('')
  const busy = ref(false)
  const native = isNative()
  const section = ref('overview')
  const panelDestination = ref({ target: '', revision: 0 })
  // 气泡只保存宿主提供的本次截图地址，切换台词时随文字一起替换。
  const bubble = ref({ text: '', kind: 'info', screenshotUrl: '', screenshotFailed: false, screenshotPending: false })
  // 托盘消息窗口只显示宿主提供的短时关键词命中提示。
  const trayNotice = ref('')
  // 原生控制台在宿主确认前按隐藏处理；浏览器预览保留当前页面的可见默认值。
  // 原生展示快照同时保留快捷键注册状态，设置页可据此显示冲突和待注册提示。
  const presentation = ref<{ visible: boolean; panelVisible: boolean; action: string; recoveryShortcut?: NativePresentation['recoveryShortcut'] }>({ visible: true, panelVisible: !native, action: '' })
  const cleanups: (() => void)[] = []
  let disposed = false
  let presentationRevision = -1
  let trayNoticeRevision = -1

  const status = computed(() => state.value?.connection.status || 'disconnected')
  const statusLabel = computed(() => ({ online: '连接正常', connecting: '正在连接', paused: '已暂停同步', backoff: '等待重连', auth_failed: '密钥验证失败', incompatible: '协议不兼容', disconnected: '尚未连接' })[status.value] || '状态未知')

  // 版本与连接代次共同排序，迟到的读取或广播不能覆盖较新的状态。
  function accept(next: AppState) {
    if (state.value && (next.revision <= state.value.revision || next.connection.generation < state.value.connection.generation)) return
    state.value = next
  }

  // 原生显隐独立于网络快照排序，旧广播不能恢复过时的窗口状态。
  function acceptPresentation(value: NativePresentation) {
    if (!Number.isSafeInteger(value.revision) || value.revision < 0 || value.revision <= presentationRevision) return
    presentationRevision = value.revision
    presentation.value = { visible: value.visible, panelVisible: value.panelVisible === true, action: value.action || '', recoveryShortcut: value.recoveryShortcut }
    acceptTrayNotice({ text: value.trayNotice, revision: value.trayNoticeRevision })
    if (typeof value.warning === 'string') nativeWarning.value = value.warning
    // 独立目的地版本只消费显式入口；普通显隐广播保留面板中的选择。
    const revision = value.panelSectionRevision
    const destination = value.panelSection
    const target = value.panelTarget
    if (typeof revision === 'number' && Number.isSafeInteger(revision) && revision > panelDestination.value.revision &&
      ((destination === 'overview' || destination === 'connections') && target === '' ||
        destination === 'settings' && target === 'notifications')) {
      section.value = destination
      panelDestination.value = { target, revision }
    }
  }

  // 初始化读取也携带宿主版本，迟到的快照不能覆盖更新的原生广播。
  function acceptHostPresentation(initial: Record<string, unknown>) {
    acceptPresentation({
      visible: initial.visible !== false, panelVisible: initial.panelVisible === true,
      action: typeof initial.action === 'string' ? initial.action : '',
      revision: typeof initial.revision === 'number' ? initial.revision : -1,
      warning: typeof initial.warning === 'string' ? initial.warning : '',
      recoveryShortcut: initial.recoveryShortcut,
      panelSection: initial.panelSection, panelTarget: initial.panelTarget, panelSectionRevision: initial.panelSectionRevision,
    })
    acceptTrayNotice({ text: initial.trayNotice, revision: initial.trayNoticeRevision })
  }

  // 即时事件负责更新托盘浮窗，展示快照补回初始化期间错过的首条提示。
  function acceptTrayNotice(value: Record<string, unknown>) {
    const revision = value.revision
    if (typeof revision !== 'number' || !Number.isSafeInteger(revision) || revision < trayNoticeRevision) return
    trayNoticeRevision = revision
    trayNotice.value = typeof value.text === 'string' ? value.text : ''
  }

  // 窗口操作共用忙碌状态与错误出口，避免重复提交。
  async function run<T>(work: () => Promise<T>): Promise<T | undefined> {
    if (busy.value) return
    busy.value = true
    error.value = ''
    try { return await work() }
    catch (reason) {
      error.value = reason instanceof Error ? reason.message : '操作未完成，请稍后重试。'
    }
    finally { busy.value = false }
  }

  // 原生菜单属于即时本地入口，不能因为面板正在保存或初始化就被全局 busy 丢弃。
  async function runLocal<T>(work: () => Promise<T>): Promise<T | undefined> {
    error.value = ''
    try { return await work() }
    catch (reason) {
      error.value = reason instanceof Error ? reason.message : '本地操作未完成，请稍后重试。'
    }
  }

  // 首次打开和后续广播使用同一份气泡字段，旧宿主省略截图时按普通台词显示。
  function acceptBubble(value: Record<string, unknown>) {
    bubble.value = {
      text: typeof value.text === 'string' ? value.text : '',
      kind: typeof value.kind === 'string' ? value.kind : 'info',
      screenshotUrl: typeof value.screenshotUrl === 'string' ? value.screenshotUrl : '',
      screenshotFailed: value.screenshotFailed === true,
      screenshotPending: value.screenshotPending === true,
    }
  }

  // 先订阅事件再读取快照，并在卸载后停止使用迟到的初始化结果。
  async function initialize() {
    if (!native) return
    disposed = false
    await run(async () => {
      let bubbleVersion = 0
      // 气泡只消费台词与原生展示事件，隐藏后也不再更新整份日志和历史状态。
      const view = new URLSearchParams(location.search).get('view')
      const needsState = view !== 'bubble' && view !== 'tray-notice'
      const offState = needsState ? await listen<AppState>('pet:state', accept) : () => {}
      const offBubble = await listen<Record<string, unknown>>('pet:bubble', value => {
        bubbleVersion++
        acceptBubble(value)
      })
      const offTrayNotice = await listen<Record<string, unknown>>('pet:tray-notice', acceptTrayNotice)
      const offPresentation = await listen<NativePresentation>('pet:presentation', acceptPresentation)
      if (disposed) { offState(); offBubble(); offTrayNotice(); offPresentation(); return }
      cleanups.push(offState, offBubble, offTrayNotice, offPresentation)
      if (needsState) {
        const initialState = await api.getState()
        if (disposed) return
        accept(initialState)
      }
      // 新建窗口可能晚于第一条广播，主动补取无敏感数据的展示快照。
      const initial = await (await desktop()).GetPresentation() || {}
      if (disposed) return
      acceptHostPresentation(initial)
      if (bubbleVersion === 0) acceptBubble(initial)
    })
  }

  // 连接操作只接收服务端返回的脱敏状态。
  function dispose() { disposed = true; cleanups.splice(0).forEach(stop => stop()) }
  async function connect(id: string) { await run(async () => accept(await api.connect(id))) }
  async function disconnect() { await run(async () => accept(await api.disconnect())) }
  async function saveProfile(input: ProfileInput) { return run(async () => { accept(await api.saveProfile(input)); return true }) }
  async function deleteProfile(id: string) { await run(async () => accept(await api.deleteProfile(id))) }

  return { state, error, nativeWarning, busy, native, section, bubble, trayNotice, presentation, status, statusLabel, accept, initialize, dispose, run, runLocal, connect, disconnect, saveProfile, deleteProfile }
})
