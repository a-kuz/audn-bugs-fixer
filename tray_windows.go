package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmClose   = 0x10
	wmTray    = 0x8001
	wmLeftUp  = 0x202
	wmRightUp = 0x205
)

// NOTIFYICONDATAW is passed by address to Shell_NotifyIconW.
type trayIcon struct {
	size               uint32
	window             uintptr
	id, flags, message uint32
	icon               uintptr
	tip                [128]uint16
	state, mask        uint32
	info               [256]uint16
	version            uint32
	title              [64]uint16
	infoFlags          uint32
	guid               windows.GUID
	balloon            uintptr
}

func menu(hwnd uintptr) uintptr {
	h, _, _ := user.NewProc("CreatePopupMenu").Call()
	if h == 0 {
		return 0
	}
	defer user.NewProc("DestroyMenu").Call(h)
	item := user.NewProc("AppendMenuW")
	item.Call(h, 0, 1, uintptr(unsafe.Pointer(wide("Открыть панель"))))
	item.Call(h, 0x800, 0, 0)
	item.Call(h, 0, 2, uintptr(unsafe.Pointer(wide("Завершить работу прокси"))))
	var pos struct{ x, y int32 }
	user.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&pos)))
	user.NewProc("SetForegroundWindow").Call(hwnd)
	choice, _, _ := user.NewProc("TrackPopupMenu").Call(h, 0x102, uintptr(pos.x), uintptr(pos.y), 0, hwnd, 0)
	user.NewProc("PostMessageW").Call(hwnd, 0, 0, 0)
	return choice
}

func addTray(hwnd uintptr) func() {
	shell := windows.NewLazySystemDLL("shell32.dll").NewProc("Shell_NotifyIconW")
	common := windows.NewLazySystemDLL("comctl32.dll")
	defaultProc := common.NewProc("DefSubclassProc")
	created, _, _ := user.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(wide("TaskbarCreated"))))
	icon, _, _ := user.NewProc("SendMessageW").Call(hwnd, 0x7f, 0, 0)
	if icon == 0 {
		icon, _, _ = user.NewProc("GetClassLongPtrW").Call(hwnd, ^uintptr(13))
	}
	if icon == 0 {
		icon, _, _ = user.NewProc("LoadIconW").Call(0, 32512)
	}
	data := &trayIcon{window: hwnd, id: 1, flags: 7, message: wmTray, icon: icon}
	data.size = uint32(unsafe.Sizeof(*data))
	copy(data.tip[:], windows.StringToUTF16(appName))
	notify := func(action uintptr) bool {
		ok, _, _ := shell.Call(action, uintptr(unsafe.Pointer(data)))
		return ok != 0
	}
	active := false
	callback := windows.NewCallback(func(h, msg, w, l, id, ref uintptr) uintptr {
		switch {
		case msg == wmClose && active:
			user.NewProc("ShowWindow").Call(h, windows.SW_HIDE)
			return 0
		case msg == wmTray:
			switch l {
			case wmLeftUp:
				showWindow(h)
			case wmRightUp:
				switch menu(h) {
				case 1:
					showWindow(h)
				case 2:
					active = false
					notify(2)
					user.NewProc("PostMessageW").Call(h, wmClose, 0, 0)
				}
			}
			return 0
		case msg == created && created != 0:
			active = notify(0)
			if !active {
				showWindow(h)
			}
		}
		result, _, _ := defaultProc.Call(h, msg, w, l)
		return result
	})
	if ok, _, _ := common.NewProc("SetWindowSubclass").Call(hwnd, callback, 1, 0); ok != 0 {
		active = notify(0)
	}
	return func() {
		if active {
			notify(2)
		}
		common.NewProc("RemoveWindowSubclass").Call(hwnd, callback, 1)
	}
}
