//go:build windows

package main

import "syscall"

const (
	wmCreate            = 0x0001
	wmDestroy           = 0x0002
	wmClose             = 0x0010
	wmTimer             = 0x0113
	wmCommand           = 0x0111
	wmSetFont           = 0x0030
	wsChild             = 0x40000000
	wsVisible           = 0x10000000
	wsTabStop           = 0x00010000
	wsBorder            = 0x00800000
	wsVScroll           = 0x00200000
	wsHScroll           = 0x00100000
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
	cbGetCurSel         = 0x0147
	cbResetContent      = 0x014B
	cbSetCurSel         = 0x014E
	cbSetDroppedWidth   = 0x0160
	cbnSelChange        = 1
	lbsNotify           = 0x0001
	lbsNoIntegralHeight = 0x0100
	lbAddString         = 0x0180
	lbResetContent      = 0x0184
	lbGetCurSel         = 0x0188
	lbnSelChange        = 1
	swShow              = 5
	mbOK                = 0x00000000
	mbYesNo             = 0x00000004
	mbIconError         = 0x00000010
	mbIconWarning       = 0x00000030
	mbIconInfo          = 0x00000040
	idYes               = 6
	bifReturnOnlyFSDirs = 0x0001
	bifNewDialogStyle   = 0x0040
	defaultGUIFont      = 17
	colorBtnFace        = 15
)

const (
	idPartitionCombo = 100 + iota
	idRefreshButton
	idDriveCombo
	idMountButton
	idSourceEdit
	idSourceBrowse
	idTargetEdit
	idUploadButton
	idUploadedList
	idDeleteFolderButton
	idLogEdit
	idLocalEFIButton
)

var (
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	ole32    = syscall.NewLazyDLL("ole32.dll")

	getModuleHandle      = kernel32.NewProc("GetModuleHandleW")
	getLogicalDrives     = kernel32.NewProc("GetLogicalDrives")
	getVolumeInformation = kernel32.NewProc("GetVolumeInformationW")
	getDiskFreeSpaceEx   = kernel32.NewProc("GetDiskFreeSpaceExW")
	multiByteToWideChar  = kernel32.NewProc("MultiByteToWideChar")
	registerClassEx      = user32.NewProc("RegisterClassExW")
	createWindowEx       = user32.NewProc("CreateWindowExW")
	defWindowProc        = user32.NewProc("DefWindowProcW")
	showWindow           = user32.NewProc("ShowWindow")
	updateWindow         = user32.NewProc("UpdateWindow")
	getMessage           = user32.NewProc("GetMessageW")
	translateMessage     = user32.NewProc("TranslateMessage")
	dispatchMessage      = user32.NewProc("DispatchMessageW")
	postQuitMessage      = user32.NewProc("PostQuitMessage")
	destroyWindow        = user32.NewProc("DestroyWindow")
	messageBox           = user32.NewProc("MessageBoxW")
	loadCursor           = user32.NewProc("LoadCursorW")
	loadIcon             = user32.NewProc("LoadIconW")
	sendMessage          = user32.NewProc("SendMessageW")
	setWindowText        = user32.NewProc("SetWindowTextW")
	getWindowText        = user32.NewProc("GetWindowTextW")
	getWindowTextLength  = user32.NewProc("GetWindowTextLengthW")
	enableWindow         = user32.NewProc("EnableWindow")
	setTimer             = user32.NewProc("SetTimer")
	isUserAnAdmin        = shell32.NewProc("IsUserAnAdmin")
	shBrowseForFolder    = shell32.NewProc("SHBrowseForFolderW")
	shGetPathFromIDList  = shell32.NewProc("SHGetPathFromIDListW")
	coInitializeEx       = ole32.NewProc("CoInitializeEx")
	coUninitialize       = ole32.NewProc("CoUninitialize")
	coTaskMemFree        = ole32.NewProc("CoTaskMemFree")
	getStockObject       = gdi32.NewProc("GetStockObject")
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
