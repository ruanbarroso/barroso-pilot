//go:build linux

package plataforma

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

// Funções extras do X11 usadas pelo Pilot (captura, XTest, desenho).
type x11Pilot struct {
	getImage      func(uintptr, uintptr, int, int, uint, uint, uint, int) uintptr
	destroyImage  func(uintptr) int
	queryPointer  func(uintptr, uintptr, unsafe.Pointer, unsafe.Pointer, unsafe.Pointer, unsafe.Pointer, unsafe.Pointer, unsafe.Pointer, unsafe.Pointer) int
	stringToSym   func(*byte) uintptr
	symToKeycode  func(uintptr, uintptr) byte
	sync          func(uintptr, int) int
	createPixmap  func(uintptr, uintptr, uint, uint, uint) uintptr
	freePixmap    func(uintptr, uintptr) int
	createGC      func(uintptr, uintptr, uint, unsafe.Pointer) uintptr
	freeGC        func(uintptr, uintptr) int
	setForeground func(uintptr, uintptr, uint) int
	setLineAttrs  func(uintptr, uintptr, uint, int, int, int) int
	drawArc       func(uintptr, uintptr, uintptr, int, int, uint, uint, int, int) int
	fillArc       func(uintptr, uintptr, uintptr, int, int, uint, uint, int, int) int
	drawLine      func(uintptr, uintptr, uintptr, int, int, int, int) int
	drawRect      func(uintptr, uintptr, uintptr, int, int, uint, uint) int
	fillRect      func(uintptr, uintptr, uintptr, int, int, uint, uint) int
	fillPolygon   func(uintptr, uintptr, uintptr, unsafe.Pointer, int, int, int) int
	loadFont      func(uintptr, *byte) uintptr
	setFont       func(uintptr, uintptr, uintptr) int
	drawString    func(uintptr, uintptr, uintptr, int, int, *byte, int) int
	textWidth     func(uintptr, *byte, int) int
	moveResize    func(uintptr, uintptr, int, int, uint, uint) int
	shapeMask     func(uintptr, uintptr, int, int, int, uintptr, int)
	fakeKey       func(uintptr, uint, int, uint) int
	fakeButton    func(uintptr, uint, int, uint) int
	fakeMotion    func(uintptr, int, int, int, uint) int
	raiseWindow   func(uintptr, uintptr) int
	queryDevice   func(uintptr, int, unsafe.Pointer) uintptr
	freeDevInfo   func(uintptr)
	setBgPixmap   func(uintptr, uintptr, uintptr) int
	keycodeToSym  func(uintptr, byte, int) uintptr
}

var (
	x11pOnce sync.Once
	x11pErr  error
	x11p     x11Pilot
)

func initX11Pilot() error {
	if err := initX11(); err != nil {
		return err
	}
	x11pOnce.Do(func() {
		carregar := func(lib string, itens map[string]any) bool {
			h, err := purego.Dlopen(lib, purego.RTLD_NOW|purego.RTLD_GLOBAL)
			if err != nil {
				x11pErr = fmt.Errorf("abrir %s: %w (instale libxtst6 e libx11-6)", lib, err)
				return false
			}
			for nome, dst := range itens {
				purego.RegisterLibFunc(dst, h, nome)
			}
			return true
		}
		if !carregar("libX11.so.6", map[string]any{
			"XGetImage": &x11p.getImage, "XDestroyImage": &x11p.destroyImage, "XQueryPointer": &x11p.queryPointer,
			"XStringToKeysym": &x11p.stringToSym, "XKeysymToKeycode": &x11p.symToKeycode, "XSync": &x11p.sync,
			"XCreatePixmap": &x11p.createPixmap, "XFreePixmap": &x11p.freePixmap, "XCreateGC": &x11p.createGC,
			"XFreeGC": &x11p.freeGC, "XSetForeground": &x11p.setForeground, "XSetLineAttributes": &x11p.setLineAttrs,
			"XDrawArc": &x11p.drawArc, "XFillArc": &x11p.fillArc, "XDrawLine": &x11p.drawLine,
			"XDrawRectangle": &x11p.drawRect, "XFillRectangle": &x11p.fillRect, "XFillPolygon": &x11p.fillPolygon,
			"XLoadQueryFont": &x11p.loadFont, "XSetFont": &x11p.setFont, "XDrawString": &x11p.drawString,
			"XTextWidth": &x11p.textWidth, "XMoveResizeWindow": &x11p.moveResize, "XRaiseWindow": &x11p.raiseWindow, "XSetWindowBackgroundPixmap": &x11p.setBgPixmap, "XKeycodeToKeysym": &x11p.keycodeToSym,
		}) {
			return
		}
		if !carregar("libXi.so.6", map[string]any{"XIQueryDevice": &x11p.queryDevice, "XIFreeDeviceInfo": &x11p.freeDevInfo}) {
			return
		}
		if !carregar("libXext.so.6", map[string]any{"XShapeCombineMask": &x11p.shapeMask}) {
			return
		}
		carregar("libXtst.so.6", map[string]any{
			"XTestFakeKeyEvent": &x11p.fakeKey, "XTestFakeButtonEvent": &x11p.fakeButton,
			"XTestFakeMotionEvent": &x11p.fakeMotion,
		})
	})
	return x11pErr
}

func abrirX11Pilot() (uintptr, error) {
	if os.Getenv("DISPLAY") == "" {
		return 0, errors.New("DISPLAY não definido: o Pilot precisa de uma sessão X11")
	}
	if err := initX11Pilot(); err != nil {
		return 0, err
	}
	return openX11()
}
