//go:build darwin && cgo

package main

/*
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdlib.h>
void runDashboard(const char *);
void dashboardError(const char *);
int isApp(void);
int reopenDashboard(void);
*/
import "C"

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"runtime"
	"unsafe"
)

func init() { runtime.LockOSThread() }

func restoreWindow(port int) bool {
	return port == 18087 && C.isApp() != 0 && C.reopenDashboard() != 0
}

func showError(err error) {
	if C.isApp() == 0 {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	message := C.CString(err.Error())
	defer C.free(unsafe.Pointer(message))
	C.dashboardError(message)
}

func standalone(s *http.Server, l net.Listener, addr string, headless bool) int {
	if headless || C.isApp() == 0 {
		fmt.Fprintln(os.Stderr, "AUDN Bugs Fixer", addr)
		return serveHTTP(s, l)
	}
	go func() {
		if err := s.Serve(l); err != nil && err != http.ErrServerClosed {
			fmt.Fprintln(os.Stderr, err)
		}
	}()
	defer s.Close()
	url := C.CString(addr + "/")
	defer C.free(unsafe.Pointer(url))
	C.runDashboard(url)
	return 0
}
