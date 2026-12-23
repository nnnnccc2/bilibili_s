//go:build windows

package main

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

type uploadResult struct {
	plan  uploadPlan
	files int
	bytes int64
	err   error
}

type application struct {
	instance     uintptr
	hwnd         uintptr
	font         uintptr
	driveCombo   uintptr
	mountButton  uintptr
	statusLabel  uintptr
	sourceEdit   uintptr
	sourceBrowse uintptr
	targetEdit   uintptr
	uploadButton uintptr
	deleteEdit   uintptr
	deleteBrowse uintptr
	deleteButton uintptr
	logEdit      uintptr
	root         string
	busy         bool
	initErr      error
	logText      string
	results      chan uploadResult
}

var currentApp *application

func main() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	admin, _, _ := isUserAnAdmin.Call()
	if admin == 0 {
		showMessage(0, "此程序需要管理员权限。请右键程序并选择“以管理员身份运行”。", "权限不足", mbOK|mbIconError)
		return
	}

	hresult, _, _ := coInitializeEx.Call(0, 2)
	if int32(hresult) < 0 {
		showMessage(0, fmt.Sprintf("初始化系统组件失败：0x%08X", uint32(hresult)), "启动失败", mbOK|mbIconError)
		return
	}
	defer coUninitialize.Call()

	if err := runUI(); err != nil {
		showMessage(0, err.Error(), "启动失败", mbOK|mbIconError)
	}
}

func runUI() error {
	instance, _, _ := getModuleHandle.Call(0)
	app := &application{
		instance: instance,
		results:  make(chan uploadResult, 1),
	}
	currentApp = app

	className := syscall.StringToUTF16Ptr("EFIManagerMainWindow")
	cursor, _, _ := loadCursor.Call(0, 32512)
	icon, _, _ := loadIcon.Call(0, 32512)
	class := wndClassEx{
		style:      0x0003,
		wndProc:    syscall.NewCallback(windowProcedure),
		instance:   instance,
		icon:       icon,
		cursor:     cursor,
		background: colorBtnFace + 1,
		className:  className,
		iconSmall:  icon,
	}
	class.size = uint32(unsafe.Sizeof(class))
	if registered, _, err := registerClassEx.Call(uintptr(unsafe.Pointer(&class))); registered == 0 {
		return fmt.Errorf("注册窗口类失败：%v", err)
	}

	title := syscall.StringToUTF16Ptr("EFI 分区管理工具")
	hwnd, _, err := createWindowEx.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		wsCaption|wsSysMenu|wsMinimizeBox,
		100,
		100,
		860,
		680,
		0,
		0,
		instance,
		0,
	)
	if hwnd == 0 {
		if app.initErr != nil {
			return app.initErr
		}
		return fmt.Errorf("创建主窗口失败：%v", err)
	}
	app.hwnd = hwnd
	showWindow.Call(hwnd, swShow)
	updateWindow.Call(hwnd)

	var message msg
	for {
		result, _, callErr := getMessage.Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0)
		if int32(result) == -1 {
			return fmt.Errorf("读取窗口消息失败：%v", callErr)
		}
		if result == 0 {
			break
		}
		translateMessage.Call(uintptr(unsafe.Pointer(&message)))
		dispatchMessage.Call(uintptr(unsafe.Pointer(&message)))
	}
	return nil
}

func windowProcedure(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	app := currentApp
	if app == nil {
		result, _, _ := defWindowProc.Call(hwnd, uintptr(message), wParam, lParam)
		return result
	}

	switch message {
	case wmCreate:
		app.hwnd = hwnd
		if err := app.createControls(); err != nil {
			app.initErr = err
			return ^uintptr(0)
		}
		return 0
	case wmCommand:
		app.handleCommand(uint16(wParam & 0xFFFF))
		return 0
	case wmTimer:
		select {
		case result := <-app.results:
			app.finishUpload(result)
		default:
		}
		return 0
	case wmClose:
		if app.busy {
			answer := showMessage(hwnd, "文件夹仍在上传。现在退出会留下不完整的文件，确定退出吗？", "上传正在进行", mbYesNo|mbIconWarning)
			if answer != idYes {
				return 0
			}
		}
		destroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		postQuitMessage.Call(0)
		return 0
	}
	result, _, _ := defWindowProc.Call(hwnd, uintptr(message), wParam, lParam)
	return result
}

func (app *application) createControls() error {
	app.font, _, _ = getStockObject.Call(defaultGUIFont)
	var err error
	create := func(className, text string, style uint32, exStyle uint32, x, y, width, height int, id int) (uintptr, error) {
		return app.createControl(className, text, style, exStyle, x, y, width, height, id)
	}

	if _, err = create("STATIC", "警告：错误修改 EFI 文件可能导致 Windows 无法启动。操作前请备份重要数据。", wsChild|wsVisible, 0, 20, 15, 800, 36, 0); err != nil {
		return err
	}
	if _, err = create("STATIC", "挂载盘符：", wsChild|wsVisible, 0, 20, 68, 125, 24, 0); err != nil {
		return err
	}
	app.driveCombo, err = create("COMBOBOX", "", wsChild|wsVisible|wsTabStop|wsVScroll|cbsDropDownList, 0, 155, 62, 100, 300, idDriveCombo)
	if err != nil {
		return err
	}
	if err = app.populateDriveLetters(); err != nil {
		return err
	}
	app.mountButton, err = create("BUTTON", "挂载 EFI", wsChild|wsVisible|wsTabStop, 0, 275, 59, 140, 32, idMountButton)
	if err != nil {
		return err
	}
	app.statusLabel, err = create("STATIC", "状态：尚未挂载", wsChild|wsVisible, 0, 440, 68, 370, 24, 0)
	if err != nil {
		return err
	}

	if _, err = create("BUTTON", "上传文件夹", wsChild|wsVisible|bsGroupBox, 0, 20, 105, 800, 170, 0); err != nil {
		return err
	}
	if _, err = create("STATIC", "来源文件夹：", wsChild|wsVisible, 0, 40, 143, 115, 24, 0); err != nil {
		return err
	}
	app.sourceEdit, err = create("EDIT", "", wsChild|wsVisible|wsTabStop|wsBorder|esAutoHScroll, wsExClientEdge, 160, 137, 475, 27, idSourceEdit)
	if err != nil {
		return err
	}
	app.sourceBrowse, err = create("BUTTON", "选择文件夹…", wsChild|wsVisible|wsTabStop, 0, 650, 134, 140, 32, idSourceBrowse)
	if err != nil {
		return err
	}
	if _, err = create("STATIC", "目标相对目录：", wsChild|wsVisible, 0, 40, 183, 115, 24, 0); err != nil {
		return err
	}
	app.targetEdit, err = create("EDIT", "", wsChild|wsVisible|wsTabStop|wsBorder|esAutoHScroll, wsExClientEdge, 160, 177, 475, 27, idTargetEdit)
	if err != nil {
		return err
	}
	if _, err = create("STATIC", "留空表示 EFI 根目录。例如填写 EFI\\Tools，\r\n上传后的位置为“目标目录\\来源文件夹名”。", wsChild|wsVisible, 0, 160, 211, 475, 42, 0); err != nil {
		return err
	}
	app.uploadButton, err = create("BUTTON", "开始上传", wsChild|wsVisible|wsTabStop, 0, 650, 216, 140, 34, idUploadButton)
	if err != nil {
		return err
	}

	if _, err = create("BUTTON", "删除 EFI 文件", wsChild|wsVisible|bsGroupBox, 0, 20, 290, 800, 115, 0); err != nil {
		return err
	}
	if _, err = create("STATIC", "文件相对路径：", wsChild|wsVisible, 0, 40, 330, 115, 24, 0); err != nil {
		return err
	}
	app.deleteEdit, err = create("EDIT", "", wsChild|wsVisible|wsTabStop|wsBorder|esAutoHScroll, wsExClientEdge, 160, 324, 475, 27, idDeleteEdit)
	if err != nil {
		return err
	}
	app.deleteBrowse, err = create("BUTTON", "选择文件…", wsChild|wsVisible|wsTabStop, 0, 650, 321, 140, 32, idDeleteBrowse)
	if err != nil {
		return err
	}
	app.deleteButton, err = create("BUTTON", "确认删除文件", wsChild|wsVisible|wsTabStop, 0, 650, 360, 140, 32, idDeleteButton)
	if err != nil {
		return err
	}

	if _, err = create("BUTTON", "操作日志", wsChild|wsVisible|bsGroupBox, 0, 20, 420, 800, 215, 0); err != nil {
		return err
	}
	app.logEdit, err = create("EDIT", "", wsChild|wsVisible|wsBorder|wsVScroll|esMultiline|esAutoVScroll|esReadOnly, wsExClientEdge, 35, 445, 770, 170, idLogEdit)
	if err != nil {
		return err
	}

	app.logText = "程序已就绪。请选择空闲盘符并挂载当前 Windows 的 EFI 分区。"
	app.setText(app.logEdit, app.logText)
	app.updateControls()
	setTimer.Call(app.hwnd, 1, 100, 0)
	return nil
}

func (app *application) createControl(className, text string, style uint32, exStyle uint32, x, y, width, height, id int) (uintptr, error) {
	classText := syscall.StringToUTF16Ptr(className)
	windowText := syscall.StringToUTF16Ptr(text)
	hwnd, _, err := createWindowEx.Call(
		uintptr(exStyle),
		uintptr(unsafe.Pointer(classText)),
		uintptr(unsafe.Pointer(windowText)),
		uintptr(style),
		uintptr(x),
		uintptr(y),
		uintptr(width),
		uintptr(height),
		app.hwnd,
		uintptr(id),
		app.instance,
		0,
	)
	if hwnd == 0 {
		return 0, fmt.Errorf("创建控件 %s 失败：%v", className, err)
	}
	sendMessage.Call(hwnd, wmSetFont, app.font, 1)
	return hwnd, nil
}

func (app *application) populateDriveLetters() error {
	mask, _, err := getLogicalDrives.Call()
	if mask == 0 {
		return fmt.Errorf("无法读取空闲盘符：%v", err)
	}
	selected := -1
	count := 0
	for letter := byte('D'); letter <= 'Z'; letter++ {
		if mask&(1<<uint(letter-'A')) != 0 {
			continue
		}
		text := syscall.StringToUTF16Ptr(string(letter))
		sendMessage.Call(app.driveCombo, cbAddString, 0, uintptr(unsafe.Pointer(text)))
		if letter == 'S' {
			selected = count
		}
		count++
	}
	if count == 0 {
		return fmt.Errorf("D 到 Z 之间没有可用于挂载的盘符")
	}
	if selected < 0 {
		selected = 0
	}
	sendMessage.Call(app.driveCombo, cbSetCurSel, uintptr(selected), 0)
	return nil
}

func (app *application) handleCommand(id uint16) {
	switch int(id) {
	case idMountButton:
		app.mount()
	case idSourceBrowse:
		app.chooseSourceFolder()
	case idUploadButton:
		app.startUpload()
	case idDeleteBrowse:
		app.chooseDeleteFile()
	case idDeleteButton:
		app.deleteFile()
	}
}

func (app *application) mount() {
	drive := strings.ToUpper(strings.TrimSpace(app.getText(app.driveCombo)))
	app.appendLog(fmt.Sprintf("正在将当前系统 EFI 分区挂载到 %s: …", drive))
	root, err := mountEFI(drive)
	if err != nil {
		app.appendLog("挂载失败：" + err.Error())
		showMessage(app.hwnd, err.Error(), "挂载失败", mbOK|mbIconError)
		return
	}
	app.root = root
	app.setText(app.statusLabel, "状态：已挂载到 "+root)
	app.appendLog("EFI 分区挂载成功：" + root)
	app.updateControls()
	showMessage(app.hwnd, "EFI 分区已挂载到 "+root+"。\r\n请谨慎修改其中的文件。", "挂载成功", mbOK|mbIconInfo)
}

func (app *application) chooseSourceFolder() {
	path, err := browseForFolder(app.hwnd, "选择要上传的文件夹")
	if err != nil {
		showMessage(app.hwnd, err.Error(), "选择文件夹失败", mbOK|mbIconError)
		return
	}
	if path != "" {
		app.setText(app.sourceEdit, path)
	}
}

func (app *application) startUpload() {
	if app.busy {
		return
	}
	plan, err := prepareUpload(app.root, app.getText(app.sourceEdit), app.getText(app.targetEdit))
	if err != nil {
		showMessage(app.hwnd, err.Error(), "无法上传", mbOK|mbIconError)
		return
	}
	if plan.exists {
		answer := showMessage(app.hwnd, "目标文件夹已存在：\r\n"+plan.destination+"\r\n\r\n同名文件将被覆盖，是否继续？", "确认覆盖", mbYesNo|mbIconWarning)
		if answer != idYes {
			return
		}
	}

	app.busy = true
	app.updateControls()
	app.appendLog("开始上传：" + plan.source + " → " + plan.destination)
	go func() {
		files, bytes, err := copyFolder(plan.source, plan.destination)
		app.results <- uploadResult{plan: plan, files: files, bytes: bytes, err: err}
	}()
}

func (app *application) finishUpload(result uploadResult) {
	app.busy = false
	app.updateControls()
	if result.err != nil {
		app.appendLog(fmt.Sprintf("上传中断：%v（已处理 %d 个文件）", result.err, result.files))
		showMessage(app.hwnd, result.err.Error()+"\r\n\r\n部分文件可能已经复制，请检查目标目录。", "上传失败", mbOK|mbIconError)
		return
	}
	message := fmt.Sprintf("上传完成：%d 个文件，%.2f MB。\r\n位置：%s", result.files, float64(result.bytes)/(1024*1024), result.plan.destination)
	app.appendLog(strings.ReplaceAll(message, "\r\n", " "))
	showMessage(app.hwnd, message, "上传完成", mbOK|mbIconInfo)
}

func (app *application) chooseDeleteFile() {
	if app.root == "" {
		showMessage(app.hwnd, "请先挂载 EFI 分区。", "尚未挂载", mbOK|mbIconWarning)
		return
	}
	path, err := browseForFile(app.hwnd, app.root)
	if err != nil {
		showMessage(app.hwnd, err.Error(), "选择文件失败", mbOK|mbIconError)
		return
	}
	if path == "" {
		return
	}
	inside, relErr := pathWithin(app.root, path)
	if relErr != nil || !inside {
		showMessage(app.hwnd, "只能选择已挂载 EFI 分区内的文件。", "路径无效", mbOK|mbIconError)
		return
	}
	relative, err := filepath.Rel(app.root, path)
	if err != nil || relative == "." {
		showMessage(app.hwnd, "无法解析文件路径。", "路径无效", mbOK|mbIconError)
		return
	}
	app.setText(app.deleteEdit, relative)
}

func (app *application) deleteFile() {
	if app.busy {
		return
	}
	relative := strings.TrimSpace(app.getText(app.deleteEdit))
	fullPath, err := resolveEFIPath(app.root, relative, false)
	if err != nil {
		showMessage(app.hwnd, err.Error(), "无法删除", mbOK|mbIconError)
		return
	}
	answer := showMessage(app.hwnd, "此操作不可撤销，确定永久删除以下文件吗？\r\n\r\n"+fullPath, "确认删除 EFI 文件", mbYesNo|mbIconWarning)
	if answer != idYes {
		return
	}
	deleted, err := deleteEFIFile(app.root, relative)
	if err != nil {
		app.appendLog("删除失败：" + err.Error())
		showMessage(app.hwnd, err.Error(), "删除失败", mbOK|mbIconError)
		return
	}
	app.setText(app.deleteEdit, "")
	app.appendLog("文件已删除：" + deleted)
	showMessage(app.hwnd, "文件已删除：\r\n"+deleted, "删除成功", mbOK|mbIconInfo)
}

func (app *application) updateControls() {
	mounted := app.root != ""
	enableWindow.Call(app.driveCombo, boolParameter(!mounted && !app.busy))
	enableWindow.Call(app.mountButton, boolParameter(!mounted && !app.busy))
	enableWindow.Call(app.sourceBrowse, boolParameter(!app.busy))
	enableWindow.Call(app.uploadButton, boolParameter(mounted && !app.busy))
	enableWindow.Call(app.deleteBrowse, boolParameter(mounted && !app.busy))
	enableWindow.Call(app.deleteButton, boolParameter(mounted && !app.busy))
}

func (app *application) appendLog(text string) {
	line := time.Now().Format("15:04:05") + "  " + text
	if app.logText != "" {
		app.logText += "\r\n"
	}
	app.logText += line
	app.setText(app.logEdit, app.logText)
}

func (app *application) setText(hwnd uintptr, text string) {
	value := syscall.StringToUTF16Ptr(text)
	setWindowText.Call(hwnd, uintptr(unsafe.Pointer(value)))
}

func (app *application) getText(hwnd uintptr) string {
	length, _, _ := getWindowTextLength.Call(hwnd)
	buffer := make([]uint16, int(length)+1)
	getWindowText.Call(hwnd, uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
	return syscall.UTF16ToString(buffer)
}

func browseForFolder(owner uintptr, title string) (string, error) {
	titleText := syscall.StringToUTF16Ptr(title)
	displayName := make([]uint16, 260)
	info := browseInfo{
		owner:       owner,
		displayName: &displayName[0],
		title:       titleText,
		flags:       bifReturnOnlyFSDirs | bifNewDialogStyle,
	}
	pidl, _, _ := shBrowseForFolder.Call(uintptr(unsafe.Pointer(&info)))
	if pidl == 0 {
		return "", nil
	}
	defer coTaskMemFree.Call(pidl)
	pathBuffer := make([]uint16, 260)
	result, _, callErr := shGetPathFromIDList.Call(pidl, uintptr(unsafe.Pointer(&pathBuffer[0])))
	if result == 0 {
		return "", fmt.Errorf("无法读取所选文件夹：%v", callErr)
	}
	return syscall.UTF16ToString(pathBuffer), nil
}

func browseForFile(owner uintptr, initialDirectory string) (string, error) {
	fileBuffer := make([]uint16, 32768)
	filter := utf16Buffer("所有文件 (*.*)\x00*.*\x00\x00")
	initial := syscall.StringToUTF16Ptr(initialDirectory)
	title := syscall.StringToUTF16Ptr("选择 EFI 分区内的文件")
	dialog := openFileName{
		owner:       owner,
		filter:      &filter[0],
		filterIndex: 1,
		file:        &fileBuffer[0],
		maxFile:     uint32(len(fileBuffer)),
		initialDir:  initial,
		title:       title,
		flags:       ofnExplorer | ofnFileMustExist | ofnPathMustExist | ofnNoChangeDir,
	}
	dialog.structSize = uint32(unsafe.Sizeof(dialog))
	result, _, _ := getOpenFileName.Call(uintptr(unsafe.Pointer(&dialog)))
	if result == 0 {
		return "", nil
	}
	return syscall.UTF16ToString(fileBuffer), nil
}

func utf16Buffer(value string) []uint16 {
	return append(utf16.Encode([]rune(value)), 0)
}

func boolParameter(value bool) uintptr {
	if value {
		return 1
	}
	return 0
}

func showMessage(owner uintptr, text, caption string, flags uint32) uintptr {
	textPointer := syscall.StringToUTF16Ptr(text)
	captionPointer := syscall.StringToUTF16Ptr(caption)
	result, _, _ := messageBox.Call(owner, uintptr(unsafe.Pointer(textPointer)), uintptr(unsafe.Pointer(captionPointer)), uintptr(flags))
	return result
}
