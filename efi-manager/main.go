//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

type uploadResult struct {
	plan  uploadPlan
	files int
	bytes int64
	err   error
}

type partitionResult struct {
	items []efiPartition
	err   error
}

type application struct {
	instance           uintptr
	hwnd               uintptr
	font               uintptr
	partitionCombo     uintptr
	refreshButton      uintptr
	driveCombo         uintptr
	mountButton        uintptr
	statusLabel        uintptr
	detailsLabel       uintptr
	sourceEdit         uintptr
	sourceBrowse       uintptr
	targetEdit         uintptr
	uploadButton       uintptr
	uploadedList       uintptr
	deleteFolderButton uintptr
	localEFIButton     uintptr
	logEdit            uintptr
	partitions         []efiPartition
	root               string
	volume             volumeInfo
	freeDriveCount     int
	history            []uploadedFolder
	historyErr         error
	visibleHistory     []int
	busy               bool
	enumBusy           bool
	enumShowResult     bool
	enumStart          time.Time
	enumTick           int
	initErr            error
	logText            string
	results            chan uploadResult
	partitionsCh       chan partitionResult
}

var currentApp *application

func main() {
	logLine("===== 启动 %s =====", buildVersion)
	logLine("日志文件：%s", logPath)
	defer func() {
		if value := recover(); value != nil {
			logPanic("main", value)
			showMessage(0, fmt.Sprintf("程序发生异常：%v\r\n\r\n诊断日志：%s", value, logPath), "启动失败", mbOK|mbIconError)
		}
	}()

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	admin, _, _ := isUserAnAdmin.Call()
	logLine("管理员权限检查结果：%v", admin)
	if admin == 0 {
		showMessage(0, "此程序需要管理员权限。请右键程序并选择“以管理员身份运行”。", "权限不足", mbOK|mbIconError)
		return
	}
	hresult, _, _ := coInitializeEx.Call(0, 2)
	logLine("CoInitializeEx 返回值：0x%08X", uint32(hresult))
	if int32(hresult) < 0 {
		showMessage(0, fmt.Sprintf("初始化系统组件失败：0x%08X", uint32(hresult)), "启动失败", mbOK|mbIconError)
		return
	}
	defer coUninitialize.Call()
	logLine("进入界面主循环")
	if err := runUI(); err != nil {
		logLine("runUI 返回错误：%v", err)
		showMessage(0, err.Error(), "启动失败", mbOK|mbIconError)
	}
	logLine("===== 正常退出 =====")
}

func runUI() error {
	instance, _, _ := getModuleHandle.Call(0)
	logLine("窗口实例句柄：0x%X", instance)
	history, historyErr := loadUploadHistory()
	if historyErr != nil {
		logLine("加载上传记录失败：%v", historyErr)
	}
	logLine("已加载上传记录 %d 条", len(history))
	app := &application{
		instance:     instance,
		history:      history,
		historyErr:   historyErr,
		results:      make(chan uploadResult, 1),
		partitionsCh: make(chan partitionResult, 1),
	}
	currentApp = app

	className := utf16Pointer("EFIManagerMainWindow")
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
		logLine("注册窗口类失败：%v", err)
		return fmt.Errorf("注册窗口类失败：%v", err)
	}
	logLine("窗口类注册成功")

	title := utf16Pointer("EFI 文件夹管理工具 " + buildVersion + "（磁盘识别版）")
	hwnd, _, err := createWindowEx.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		wsCaption|wsSysMenu|wsMinimizeBox,
		80,
		30,
		900,
		890,
		0,
		0,
		instance,
		0,
	)
	if hwnd == 0 {
		if app.initErr != nil {
			logLine("创建控件失败：%v", app.initErr)
			return app.initErr
		}
		logLine("创建主窗口失败：%v", err)
		return fmt.Errorf("创建主窗口失败：%v", err)
	}
	logLine("主窗口创建成功：0x%X", hwnd)
	app.hwnd = hwnd
	showWindow.Call(hwnd, swShow)
	updateWindow.Call(hwnd)
	app.refreshPartitions(false)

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
	defer func() {
		if value := recover(); value != nil {
			logPanic(fmt.Sprintf("windowProcedure(msg=0x%X)", message), value)
		}
	}()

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
		app.handleCommand(uint16(wParam&0xFFFF), uint16((wParam>>16)&0xFFFF))
		return 0
	case wmTimer:
		select {
		case result := <-app.results:
			app.finishUpload(result)
		default:
		}
		select {
		case result := <-app.partitionsCh:
			app.finishEnumeration(result)
		default:
		}
		app.tickEnumerationProgress()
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

	if _, err = create("STATIC", "警告：EFI 文件与系统启动有关。请先核对“该磁盘上的卷”是否为你要改的那块硬盘，并备份重要数据。", wsChild|wsVisible, 0, 20, 12, 840, 34, 0); err != nil {
		return err
	}
	if _, err = create("BUTTON", "1. 选择并挂载 EFI 分区", wsChild|wsVisible|bsGroupBox, 0, 20, 52, 840, 212, 0); err != nil {
		return err
	}
	if _, err = create("STATIC", "EFI 分区：", wsChild|wsVisible, 0, 40, 86, 90, 24, 0); err != nil {
		return err
	}
	app.partitionCombo, err = create("COMBOBOX", "", wsChild|wsVisible|wsTabStop|wsVScroll|cbsDropDownList, 0, 135, 80, 555, 300, idPartitionCombo)
	if err != nil {
		return err
	}
	sendMessage.Call(app.partitionCombo, cbSetDroppedWidth, 980, 0)
	app.refreshButton, err = create("BUTTON", "刷新磁盘", wsChild|wsVisible|wsTabStop, 0, 705, 77, 115, 32, idRefreshButton)
	if err != nil {
		return err
	}
	if _, err = create("STATIC", "挂载盘符：", wsChild|wsVisible, 0, 40, 126, 90, 24, 0); err != nil {
		return err
	}
	app.driveCombo, err = create("COMBOBOX", "", wsChild|wsVisible|wsTabStop|wsVScroll|cbsDropDownList, 0, 135, 119, 90, 300, idDriveCombo)
	if err != nil {
		return err
	}
	app.mountButton, err = create("BUTTON", "挂载 / 打开 EFI", wsChild|wsVisible|wsTabStop, 0, 245, 116, 150, 34, idMountButton)
	if err != nil {
		return err
	}
	app.localEFIButton, err = create("BUTTON", "挂载本机 EFI", wsChild|wsVisible|wsTabStop, 0, 405, 116, 150, 34, idLocalEFIButton)
	if err != nil {
		return err
	}
	app.detailsLabel, err = create("STATIC", "正在检测 EFI 分区…", wsChild|wsVisible, 0, 40, 156, 790, 100, 0)
	if err != nil {
		return err
	}
	app.statusLabel, err = create("STATIC", "状态：尚未挂载", wsChild|wsVisible, 0, 20, 270, 840, 22, 0)
	if err != nil {
		return err
	}

	if _, err = create("BUTTON", "2. 上传文件夹", wsChild|wsVisible|bsGroupBox, 0, 20, 300, 840, 160, 0); err != nil {
		return err
	}
	if _, err = create("STATIC", "来源文件夹：", wsChild|wsVisible, 0, 40, 337, 110, 24, 0); err != nil {
		return err
	}
	app.sourceEdit, err = create("EDIT", "", wsChild|wsVisible|wsTabStop|wsBorder|esAutoHScroll, wsExClientEdge, 155, 331, 490, 27, idSourceEdit)
	if err != nil {
		return err
	}
	app.sourceBrowse, err = create("BUTTON", "选择文件夹…", wsChild|wsVisible|wsTabStop, 0, 660, 328, 160, 32, idSourceBrowse)
	if err != nil {
		return err
	}
	if _, err = create("STATIC", "目标相对目录：", wsChild|wsVisible, 0, 40, 377, 110, 24, 0); err != nil {
		return err
	}
	app.targetEdit, err = create("EDIT", `EFI\Uploads`, wsChild|wsVisible|wsTabStop|wsBorder|esAutoHScroll, wsExClientEdge, 155, 371, 490, 27, idTargetEdit)
	if err != nil {
		return err
	}
	if _, err = create("STATIC", "默认上传到 EFI\\Uploads\\来源文件夹名。目标目录留空表示 EFI 根目录。", wsChild|wsVisible, 0, 155, 409, 490, 30, 0); err != nil {
		return err
	}
	app.uploadButton, err = create("BUTTON", "开始上传", wsChild|wsVisible|wsTabStop, 0, 660, 400, 160, 36, idUploadButton)
	if err != nil {
		return err
	}

	if _, err = create("BUTTON", "3. 删除通过本程序上传的文件夹（仅显示当前 EFI 卷）", wsChild|wsVisible|bsGroupBox, 0, 20, 470, 840, 180, 0); err != nil {
		return err
	}
	app.uploadedList, err = create("LISTBOX", "", wsChild|wsVisible|wsTabStop|wsBorder|wsVScroll|wsHScroll|lbsNotify|lbsNoIntegralHeight, wsExClientEdge, 40, 500, 600, 130, idUploadedList)
	if err != nil {
		return err
	}
	app.deleteFolderButton, err = create("BUTTON", "删除选中文件夹", wsChild|wsVisible|wsTabStop, 0, 660, 500, 160, 36, idDeleteFolderButton)
	if err != nil {
		return err
	}
	if _, err = create("STATIC", "从左侧列表选择后删除。\r\n将删除整个文件夹及其内容，\r\n操作不可撤销。", wsChild|wsVisible, 0, 660, 550, 160, 66, 0); err != nil {
		return err
	}

	if _, err = create("BUTTON", "操作日志", wsChild|wsVisible|bsGroupBox, 0, 20, 658, 840, 150, 0); err != nil {
		return err
	}
	app.logEdit, err = create("EDIT", "", wsChild|wsVisible|wsBorder|wsVScroll|esMultiline|esAutoVScroll|esReadOnly, wsExClientEdge, 35, 683, 810, 105, idLogEdit)
	if err != nil {
		return err
	}

	app.logText = buildVersion + " 已启动。诊断日志：" + logPath
	app.setText(app.logEdit, app.logText)
	if app.historyErr != nil {
		app.appendLog(app.historyErr.Error())
	}
	app.updateControls()
	setTimer.Call(app.hwnd, 1, 100, 0)
	logLine("控件创建完成")
	return nil
}

func (app *application) createControl(className, text string, style uint32, exStyle uint32, x, y, width, height, id int) (uintptr, error) {
	classText := utf16Pointer(className)
	windowText := utf16Pointer(text)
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

func (app *application) refreshPartitions(showResult bool) {
	if app.root != "" || app.busy || app.enumBusy {
		return
	}
	app.enumBusy = true
	app.enumShowResult = showResult
	app.enumStart = time.Now()
	app.enumTick = -1
	app.setText(app.detailsLabel, "正在检测 EFI 分区，请稍候…")
	app.partitions = nil
	sendMessage.Call(app.partitionCombo, cbResetContent, 0, 0)
	app.populateDriveLetters()
	app.updateControls()
	logLine("开始后台检测 EFI 分区")
	go func() {
		defer func() {
			if value := recover(); value != nil {
				logPanic("enumerateEFIPartitions", value)
				app.partitionsCh <- partitionResult{err: fmt.Errorf("检测分区时发生异常：%v", value)}
			}
		}()
		items, err := enumerateEFIPartitions()
		app.partitionsCh <- partitionResult{items: items, err: err}
	}()
}

func (app *application) finishEnumeration(result partitionResult) {
	app.enumBusy = false
	showResult := app.enumShowResult
	if result.err != nil {
		logLine("检测 EFI 分区失败：%v", result.err)
		app.setText(app.detailsLabel, "EFI 分区检测失败。")
		app.appendLog(result.err.Error())
		if showResult {
			showMessage(app.hwnd, result.err.Error(), "检测失败", mbOK|mbIconError)
		}
		app.updateControls()
		return
	}
	logLine("检测到 %d 个 EFI 分区", len(result.items))
	app.partitions = result.items
	selected := 0
	for index, partition := range result.items {
		text := utf16Pointer(partition.summary())
		sendMessage.Call(app.partitionCombo, cbAddString, 0, uintptr(unsafe.Pointer(text)))
		if partition.IsSystem {
			selected = index
		}
	}
	if len(result.items) == 0 {
		app.setText(app.detailsLabel, "未检测到 EFI 系统分区。请确认磁盘使用 GPT 分区表。")
		app.appendLog("未检测到 EFI 系统分区")
		if showResult {
			showMessage(app.hwnd, "未检测到 EFI 系统分区。请检查磁盘连接和 GPT 分区类型。", "没有可用分区", mbOK|mbIconInfo)
		}
	} else {
		sendMessage.Call(app.partitionCombo, cbSetCurSel, uintptr(selected), 0)
		app.appendLog(fmt.Sprintf("检测到 %d 个 EFI 分区，请核对磁盘信息后选择", len(result.items)))
		app.updatePartitionDetails()
	}
	app.updateControls()
}

func (app *application) populateDriveLetters() {
	sendMessage.Call(app.driveCombo, cbResetContent, 0, 0)
	app.freeDriveCount = 0
	mask, _, err := getLogicalDrives.Call()
	if mask == 0 {
		app.appendLog(fmt.Sprintf("无法读取空闲盘符：%v", err))
		return
	}
	selected := -1
	for letter := byte('D'); letter <= 'Z'; letter++ {
		if mask&(1<<uint(letter-'A')) != 0 {
			continue
		}
		text := utf16Pointer(string(letter))
		sendMessage.Call(app.driveCombo, cbAddString, 0, uintptr(unsafe.Pointer(text)))
		if letter == 'S' {
			selected = app.freeDriveCount
		}
		app.freeDriveCount++
	}
	if app.freeDriveCount > 0 {
		if selected < 0 {
			selected = 0
		}
		sendMessage.Call(app.driveCombo, cbSetCurSel, uintptr(selected), 0)
	}
}

func (app *application) selectedPartition() (efiPartition, bool) {
	selection, _, _ := sendMessage.Call(app.partitionCombo, cbGetCurSel, 0, 0)
	index := int32(selection)
	if index < 0 || int(index) >= len(app.partitions) {
		return efiPartition{}, false
	}
	return app.partitions[int(index)], true
}

func (app *application) updatePartitionDetails() {
	partition, ok := app.selectedPartition()
	if !ok {
		app.setText(app.detailsLabel, "尚未选择 EFI 分区。")
		return
	}
	app.setText(app.detailsLabel, partition.details())
	app.updateControls()
}

func (app *application) handleCommand(id, notification uint16) {
	switch int(id) {
	case idPartitionCombo:
		if notification == cbnSelChange {
			app.updatePartitionDetails()
		}
	case idRefreshButton:
		app.refreshPartitions(true)
	case idMountButton:
		app.mount()
	case idLocalEFIButton:
		app.mountLocalEFI()
	case idSourceBrowse:
		app.chooseSourceFolder()
	case idUploadButton:
		app.startUpload()
	case idUploadedList:
		if notification == lbnSelChange {
			app.updateControls()
		}
	case idDeleteFolderButton:
		app.deleteSelectedFolder()
	}
}

func (app *application) mount() {
	partition, ok := app.selectedPartition()
	if !ok {
		showMessage(app.hwnd, "请先选择一个 EFI 分区。", "尚未选择", mbOK|mbIconWarning)
		return
	}
	drive := strings.ToUpper(strings.TrimSpace(app.getText(app.driveCombo)))
	app.appendLog(fmt.Sprintf("正在打开磁盘 %d 的分区 %d（%s）…", partition.DiskNumber, partition.PartitionNumber, partition.DiskName))
	logLine("挂载请求：磁盘 %d 分区 %d 盘符 %s", partition.DiskNumber, partition.PartitionNumber, drive)
	root, err := mountEFI(partition, drive)
	if err != nil {
		logLine("挂载失败：%v", err)
		app.appendLog("挂载失败：" + err.Error())
		showMessage(app.hwnd, err.Error(), "挂载失败", mbOK|mbIconError)
		return
	}
	logLine("挂载成功：%s", root)
	app.root = root
	app.applyMount(partition, root)
	showMessage(app.hwnd, "已打开以下 EFI 分区：\r\n\r\n"+app.getText(app.statusLabel)+"\r\n\r\n下一步可选择要上传的文件夹。", "挂载成功", mbOK|mbIconInfo)
}

func (app *application) applyMount(partition efiPartition, root string) {
	app.root = root
	app.volume = queryVolumeInfo(root, partition)
	status := fmt.Sprintf("已打开：%s · %s · 可用 %s / 共 %s", root, app.volume.fileSystem, formatBytes(app.volume.free), formatBytes(app.volume.total))
	if partition.DiskNumber >= 0 {
		status = fmt.Sprintf("已打开：磁盘 %d · 分区 %d · %s · %s · %s · 可用 %s / 共 %s", partition.DiskNumber, partition.PartitionNumber, partition.DiskName, root, app.volume.fileSystem, formatBytes(app.volume.free), formatBytes(app.volume.total))
	}
	app.setText(app.statusLabel, status)
	app.appendLog("EFI 分区已打开：" + status)
	logLine("已打开 %s（卷标识 %s）", root, app.volume.key)
	app.refreshUploadedFolders()
	app.updateControls()
}

func firstFreeDriveLetter() string {
	mask, _, _ := getLogicalDrives.Call()
	if mask == 0 {
		return ""
	}
	for letter := byte('D'); letter <= 'Z'; letter++ {
		if mask&(1<<uint(letter-'A')) == 0 {
			return string(letter)
		}
	}
	return ""
}

func (app *application) mountLocalEFI() {
	if app.root != "" || app.busy {
		return
	}
	drive := strings.ToUpper(strings.TrimSpace(app.getText(app.driveCombo)))
	if drive == "" {
		drive = firstFreeDriveLetter()
	}
	if drive == "" {
		showMessage(app.hwnd, "D 到 Z 之间没有空闲盘符，无法挂载。", "无法挂载", mbOK|mbIconError)
		return
	}
	partition := efiPartition{DiskNumber: -1, DiskName: "当前 Windows 系统 EFI", IsSystem: true}
	logLine("请求挂载本机系统 EFI 到 %s:", drive)
	app.appendLog("正在挂载本机系统 EFI 到 " + drive + ": …")
	root, err := mountEFI(partition, drive)
	if err != nil {
		logLine("挂载本机 EFI 失败：%v", err)
		app.appendLog("挂载本机 EFI 失败：" + err.Error())
		showMessage(app.hwnd, err.Error(), "挂载失败", mbOK|mbIconError)
		return
	}
	logLine("挂载本机 EFI 成功：%s", root)
	app.applyMount(partition, root)
	showMessage(app.hwnd, "已挂载当前 Windows 的 EFI 分区：\r\n\r\n"+app.getText(app.statusLabel)+"\r\n\r\n可继续选择文件夹上传。", "挂载成功", mbOK|mbIconInfo)
}

func (app *application) tickEnumerationProgress() {
	if !app.enumBusy {
		return
	}
	seconds := int(time.Since(app.enumStart).Seconds())
	if seconds == app.enumTick {
		return
	}
	app.enumTick = seconds
	app.setText(app.detailsLabel, fmt.Sprintf("正在检测 EFI 分区… 已用 %d 秒\r\n（若长时间无响应，点击“挂载本机 EFI”可直接挂载当前系统的 EFI 分区）", seconds))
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
	relative, err := filepath.Rel(app.root, plan.destination)
	if err != nil {
		showMessage(app.hwnd, "无法生成上传记录路径。", "无法上传", mbOK|mbIconError)
		return
	}
	if plan.exists {
		if !app.hasUploadRecord(relative) {
			showMessage(app.hwnd, "目标文件夹已经存在，但不是由本程序上传。\r\n\r\n为避免以后误删原有文件，请更换目标目录或来源文件夹名。", "目标目录已存在", mbOK|mbIconWarning)
			return
		}
		answer := showMessage(app.hwnd, "这是此前通过本程序上传的文件夹。\r\n同名文件将被覆盖，其他已有文件会保留。\r\n\r\n是否继续？", "更新已上传文件夹", mbYesNo|mbIconWarning)
		if answer != idYes {
			return
		}
	}

	app.busy = true
	app.updateControls()
	app.appendLog("开始上传：" + plan.source + " → " + plan.destination)
	go func() {
		defer func() {
			if value := recover(); value != nil {
				logPanic("copyFolder", value)
				app.results <- uploadResult{plan: plan, err: fmt.Errorf("复制时发生异常：%v", value)}
			}
		}()
		files, bytes, err := copyFolder(plan.source, plan.destination)
		app.results <- uploadResult{plan: plan, files: files, bytes: bytes, err: err}
	}()
}

func (app *application) finishUpload(result uploadResult) {
	app.busy = false
	if result.err != nil {
		if info, statErr := os.Stat(result.plan.destination); statErr == nil && info.IsDir() {
			if relative, relErr := filepath.Rel(app.root, result.plan.destination); relErr == nil {
				app.upsertUploadRecord(relative, result.plan.source)
				app.refreshUploadedFolders()
			}
		}
		app.updateControls()
		app.appendLog(fmt.Sprintf("上传中断：%v（已处理 %d 个文件）", result.err, result.files))
		showMessage(app.hwnd, result.err.Error()+"\r\n\r\n部分文件可能已经复制。可在下方列表选中该文件夹后重试上传或删除。", "上传失败", mbOK|mbIconError)
		return
	}
	relative, err := filepath.Rel(app.root, result.plan.destination)
	if err == nil {
		app.upsertUploadRecord(relative, result.plan.source)
	}
	app.refreshUploadedFolders()
	app.updateControls()
	message := fmt.Sprintf("上传完成：%d 个文件，%.2f MB。\r\n位置：%s\r\n\r\n该文件夹已加入下方“已上传文件夹”列表。", result.files, float64(result.bytes)/(1024*1024), result.plan.destination)
	app.appendLog(strings.ReplaceAll(message, "\r\n", " "))
	showMessage(app.hwnd, message, "上传完成", mbOK|mbIconInfo)
}

func (app *application) hasUploadRecord(relative string) bool {
	for _, record := range app.history {
		if sameVolumeAndPath(record, app.volume.key, relative) {
			return true
		}
	}
	return false
}

func (app *application) upsertUploadRecord(relative, source string) {
	for index := range app.history {
		if sameVolumeAndPath(app.history[index], app.volume.key, relative) {
			app.history[index].RelativePath = relative
			app.history[index].Source = source
			app.history[index].UploadedAt = time.Now()
			app.persistHistory()
			return
		}
	}
	app.history = append(app.history, uploadedFolder{
		VolumeKey:    app.volume.key,
		RelativePath: relative,
		Source:       source,
		UploadedAt:   time.Now(),
	})
	app.persistHistory()
}

func (app *application) persistHistory() {
	if err := saveUploadHistory(app.history); err != nil {
		app.appendLog(err.Error())
		showMessage(app.hwnd, err.Error()+"\r\n\r\n上传记录仅在本次运行中保留。", "记录保存失败", mbOK|mbIconWarning)
	}
}

func (app *application) refreshUploadedFolders() {
	sendMessage.Call(app.uploadedList, lbResetContent, 0, 0)
	app.visibleHistory = app.visibleHistory[:0]
	if app.root == "" {
		return
	}
	for index, record := range app.history {
		if record.VolumeKey != app.volume.key {
			continue
		}
		app.visibleHistory = append(app.visibleHistory, index)
		text := fmt.Sprintf("%s    （%s 上传）", record.RelativePath, record.UploadedAt.Format("2006-01-02 15:04"))
		value := utf16Pointer(text)
		sendMessage.Call(app.uploadedList, lbAddString, 0, uintptr(unsafe.Pointer(value)))
	}
}

func (app *application) deleteSelectedFolder() {
	if app.busy || app.root == "" {
		return
	}
	selection, _, _ := sendMessage.Call(app.uploadedList, lbGetCurSel, 0, 0)
	selected := int32(selection)
	if selected < 0 || int(selected) >= len(app.visibleHistory) {
		showMessage(app.hwnd, "请先从列表中选择要删除的上传文件夹。", "尚未选择", mbOK|mbIconWarning)
		return
	}
	historyIndex := app.visibleHistory[int(selected)]
	if historyIndex < 0 || historyIndex >= len(app.history) {
		return
	}
	record := app.history[historyIndex]
	fullPath, err := resolveEFIPath(app.root, record.RelativePath, false)
	if err != nil {
		showMessage(app.hwnd, err.Error(), "无法删除", mbOK|mbIconError)
		return
	}
	answer := showMessage(app.hwnd, "确定永久删除以下整个文件夹及其全部内容吗？\r\n\r\n"+fullPath+"\r\n\r\n此操作不可撤销。", "确认删除已上传文件夹", mbYesNo|mbIconWarning)
	if answer != idYes {
		return
	}
	deleted, err := deleteUploadedFolder(app.root, record.RelativePath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		app.appendLog("删除失败：" + err.Error())
		showMessage(app.hwnd, err.Error(), "删除失败", mbOK|mbIconError)
		return
	}
	app.history = append(app.history[:historyIndex], app.history[historyIndex+1:]...)
	app.persistHistory()
	app.refreshUploadedFolders()
	app.updateControls()
	if errors.Is(err, os.ErrNotExist) {
		app.appendLog("文件夹已不存在，已移除上传记录：" + fullPath)
		showMessage(app.hwnd, "文件夹已经不存在，上传记录已移除。", "记录已清理", mbOK|mbIconInfo)
		return
	}
	app.appendLog("已上传文件夹及其内容已删除：" + deleted)
	showMessage(app.hwnd, "文件夹及其全部内容已删除：\r\n"+deleted, "删除成功", mbOK|mbIconInfo)
}

func (app *application) updateControls() {
	preMount := app.root == "" && !app.busy && !app.enumBusy
	mounted := app.root != "" && !app.busy
	partition, hasPartition := app.selectedPartition()
	enableWindow.Call(app.partitionCombo, boolParameter(preMount))
	enableWindow.Call(app.refreshButton, boolParameter(preMount))
	enableWindow.Call(app.driveCombo, boolParameter(preMount && hasPartition && partition.DriveLetter == "" && app.freeDriveCount > 0))
	enableWindow.Call(app.mountButton, boolParameter(preMount && hasPartition && (partition.DriveLetter != "" || app.freeDriveCount > 0)))
	enableWindow.Call(app.localEFIButton, boolParameter(preMount))
	enableWindow.Call(app.sourceBrowse, boolParameter(!app.busy))
	enableWindow.Call(app.uploadButton, boolParameter(mounted))
	selection, _, _ := sendMessage.Call(app.uploadedList, lbGetCurSel, 0, 0)
	enableWindow.Call(app.deleteFolderButton, boolParameter(mounted && int32(selection) >= 0))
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
	value := utf16Pointer(text)
	setWindowText.Call(hwnd, uintptr(unsafe.Pointer(value)))
}

func (app *application) getText(hwnd uintptr) string {
	length, _, _ := getWindowTextLength.Call(hwnd)
	buffer := make([]uint16, int(length)+1)
	getWindowText.Call(hwnd, uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
	return syscall.UTF16ToString(buffer)
}

func browseForFolder(owner uintptr, title string) (string, error) {
	titleText := utf16Pointer(title)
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

func boolParameter(value bool) uintptr {
	if value {
		return 1
	}
	return 0
}

// utf16Pointer 与 syscall.StringToUTF16Ptr 等价，但会先剔除 NUL，
// 避免 "string with NUL passed to StringToUTF16" 导致进程崩溃。
func utf16Pointer(text string) *uint16 {
	return syscall.StringToUTF16Ptr(cleanText(text))
}

func showMessage(owner uintptr, text, caption string, flags uint32) uintptr {
	textPointer := utf16Pointer(text)
	captionPointer := utf16Pointer(caption)
	result, _, _ := messageBox.Call(owner, uintptr(unsafe.Pointer(textPointer)), uintptr(unsafe.Pointer(captionPointer)), uintptr(flags))
	return result
}
