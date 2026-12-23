//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

const (
	wmCreate            = 0x0001
	wmDestroy           = 0x0002
	wmClose             = 0x0010
	wmTimer             = 0x0113
	wmCommand           = 0x0111
	wmSetFont           = 0x0030
	wmUser              = 0x0400
	wsChild             = 0x40000000
	wsVisible           = 0x10000000
	wsTabStop           = 0x00010000
	wsBorder            = 0x00800000
	wsVScroll           = 0x00200000
	wsCaption           = 0x00C00000
	wsSysMenu           = 0x00080000
	wsMinimizeBox       = 0x00020000
	wsExClientEdge      = 0x00000200
	esAutoHScroll       = 0x0080
	esAutoVScroll       = 0x0040
	esMultiline         = 0x0004
	esReadOnly          = 0x0800
	bsGroupBox          = 0x0007
	cbsDropDownList     = 0x0003
	cbAddString         = 0x0143
	cbSetCurSel         = 0x014E
	swShow              = 5
	mbOK                = 0x00000000
	mbYesNo             = 0x00000004
	mbIconError         = 0x00000010
	mbIconQuestion      = 0x00000020
	mbIconWarning       = 0x00000030
	mbIconInfo          = 0x00000040
	idYes               = 6
	bifReturnOnlyFSDirs = 0x0001
	bifNewDialogStyle   = 0x0040
	ofnNoChangeDir      = 0x00000008
	ofnFileMustExist    = 0x00001000
	ofnPathMustExist    = 0x00000800
	ofnExplorer         = 0x00080000
	defaultGUIFont      = 17
	colorBtnFace        = 15
)

const (
	idDriveCombo = 100 + iota
	idMountButton
	idSourceEdit
	idSourceBrowse
	idTargetEdit
	idUploadButton
	idDeleteEdit
	idDeleteBrowse
	idDeleteButton
	idLogEdit
)

var (
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	ole32    = syscall.NewLazyDLL("ole32.dll")
	comdlg32 = syscall.NewLazyDLL("comdlg32.dll")

	getModuleHandle     = kernel32.NewProc("GetModuleHandleW")
	getLogicalDrives    = kernel32.NewProc("GetLogicalDrives")
	multiByteToWideChar = kernel32.NewProc("MultiByteToWideChar")
	registerClassEx     = user32.NewProc("RegisterClassExW")
	createWindowEx      = user32.NewProc("CreateWindowExW")
	defWindowProc       = user32.NewProc("DefWindowProcW")
	showWindow          = user32.NewProc("ShowWindow")
	updateWindow        = user32.NewProc("UpdateWindow")
	getMessage          = user32.NewProc("GetMessageW")
	translateMessage    = user32.NewProc("TranslateMessage")
	dispatchMessage     = user32.NewProc("DispatchMessageW")
	postQuitMessage     = user32.NewProc("PostQuitMessage")
	destroyWindow       = user32.NewProc("DestroyWindow")
	messageBox          = user32.NewProc("MessageBoxW")
	loadCursor          = user32.NewProc("LoadCursorW")
	loadIcon            = user32.NewProc("LoadIconW")
	sendMessage         = user32.NewProc("SendMessageW")
	setWindowText       = user32.NewProc("SetWindowTextW")
	getWindowText       = user32.NewProc("GetWindowTextW")
	getWindowTextLength = user32.NewProc("GetWindowTextLengthW")
	enableWindow        = user32.NewProc("EnableWindow")
	setTimer            = user32.NewProc("SetTimer")
	isUserAnAdmin       = shell32.NewProc("IsUserAnAdmin")
	shBrowseForFolder   = shell32.NewProc("SHBrowseForFolderW")
	shGetPathFromIDList = shell32.NewProc("SHGetPathFromIDListW")
	coInitializeEx      = ole32.NewProc("CoInitializeEx")
	coUninitialize      = ole32.NewProc("CoUninitialize")
	coTaskMemFree       = ole32.NewProc("CoTaskMemFree")
	getOpenFileName     = comdlg32.NewProc("GetOpenFileNameW")
	getStockObject      = gdi32.NewProc("GetStockObject")
)

type wndClassEx struct {
	size       uint32
	style      uint32
	wndProc    uintptr
	clsExtra   int32
	wndExtra   int32
	instance   uintptr
	icon       uintptr
	cursor     uintptr
	background uintptr
	menuName   *uint16
	className  *uint16
	iconSmall  uintptr
}

type point struct {
	x int32
	y int32
}

type msg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
	private uint32
}

type browseInfo struct {
	owner       uintptr
	root        uintptr
	displayName *uint16
	title       *uint16
	flags       uint32
	callback    uintptr
	lParam      uintptr
	image       int32
}

type openFileName struct {
	structSize    uint32
	owner         uintptr
	instance      uintptr
	filter        *uint16
	customFilter  *uint16
	maxCustFilter uint32
	filterIndex   uint32
	file          *uint16
	maxFile       uint32
	fileTitle     *uint16
	maxFileTitle  uint32
	initialDir    *uint16
	title         *uint16
	flags         uint32
	fileOffset    uint16
	fileExtension uint16
	defaultExt    *uint16
	custData      uintptr
	hook          uintptr
	templateName  *uint16
	reserved      unsafe.Pointer
	reservedSize  uint32
	flagsEx       uint32
}
