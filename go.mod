module autobgi-pet

// 本地保留 Wails 的 Windows 不激活窗口修复，避免气泡显示时抢走输入焦点。
replace github.com/wailsapp/wails/v3 => ./third_party/wails

go 1.26.0

toolchain go1.26.10

require (
	github.com/wailsapp/wails/v3 v3.0.0
	golang.org/x/image v0.45.0
	golang.org/x/sys v0.48.0
)

require (
	github.com/adrg/xdg v0.5.3 // indirect
	github.com/coder/websocket v1.8.14 // indirect
	github.com/go-ole/go-ole v1.3.0 // indirect
	github.com/godbus/dbus/v5 v5.2.2 // indirect
	github.com/mattn/go-colorable v0.1.14 // indirect
	github.com/mattn/go-isatty v0.0.20 // indirect
)
