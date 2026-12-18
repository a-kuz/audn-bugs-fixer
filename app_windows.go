package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	webview "github.com/jchv/go-webview2"
	"github.com/jchv/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
)

const appName = "AUDN Bugs Fixer"

var user = windows.NewLazySystemDLL("user32.dll")

func wide(s string) *uint16 { return windows.StringToUTF16Ptr(s) }
func showError(err error) {
	windows.MessageBox(0, wide(err.Error()), wide(appName), windows.MB_ICONERROR)
}
func title(port int) string {
	if port == 18087 {
		return appName
	}
	return fmt.Sprintf("%s · %d", appName, port)
}
func restoreWindow(port int) bool {
	if port == 0 {
		return false
	}
	hwnd, _, _ := user.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(wide("webview"))), uintptr(unsafe.Pointer(wide(title(port)))))
	if hwnd == 0 {
		return false
	}
	showWindow(hwnd)
	return true
}
func showWindow(hwnd uintptr) {
	state := uintptr(windows.SW_SHOW)
	if minimized, _, _ := user.NewProc("IsIconic").Call(hwnd); minimized != 0 {
		state = windows.SW_RESTORE
	}
	user.NewProc("ShowWindow").Call(hwnd, state)
	user.NewProc("SetForegroundWindow").Call(hwnd)
}

func standalone(s *http.Server, l net.Listener, addr string, headless bool) int {
	if headless {
		return serveHTTP(s, l)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.SetDefaultDllDirectories(windows.LOAD_LIBRARY_SEARCH_SYSTEM32); err != nil {
		showError(err)
		return 1
	}
	ver, err := webviewloader.GetInstalledVersion()
	if ver == "" || err != nil {
		showError(fmt.Errorf("Install Microsoft Edge WebView2 Runtime, then restart AUDN Bugs Fixer.\nhttps://developer.microsoft.com/microsoft-edge/webview2/"))
		return 1
	}
	home, err := os.UserCacheDir()
	if err != nil {
		showError(err)
		return 1
	}
	port := l.Addr().(*net.TCPAddr).Port
	data := filepath.Join(home, "audn-bugs-fixer", "WebView2")
	if err := os.MkdirAll(data, 0700); err != nil {
		showError(err)
		return 1
	}
	metric := user.NewProc("GetSystemMetrics")
	screenW, _, _ := metric.Call(0)
	screenH, _, _ := metric.Call(1)
	scale, _, _ := user.NewProc("GetDpiForSystem").Call()
	width := min(screenW*94/100, 1280*scale/96)
	height := min(screenH*87/100, 900*scale/96)
	view := webview.NewWithOptions(webview.WebViewOptions{
		AutoFocus: true, DataPath: data,
		WindowOptions: webview.WindowOptions{Title: title(port), Width: uint(width), Height: uint(height), IconId: 2, Center: true},
	})
	if view == nil {
		showError(fmt.Errorf("Unable to create the WebView2 window"))
		return 1
	}
	defer view.Destroy()
	hwnd := uintptr(view.Window())
	dark := uint32(1)
	windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmSetWindowAttribute").Call(hwnd, 20, uintptr(unsafe.Pointer(&dark)), 4)
	view.SetSize(420, 420, webview.HintMin)
	removeTray := addTray(hwnd)
	defer removeTray()
	go func() {
		if err := s.Serve(l); err != nil && err != http.ErrServerClosed {
			view.Dispatch(func() { showError(err); view.Terminate() })
		}
	}()
	defer s.Close()
	view.Navigate(addr + "/")
	view.Run()
	return 0
}

func platformLauncher() launcher { return launcher{} }
