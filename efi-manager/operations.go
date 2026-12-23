//go:build windows

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

type efiPartition struct {
	DiskNumber      int      `json:"DiskNumber"`
	PartitionNumber int      `json:"PartitionNumber"`
	DiskName        string   `json:"DiskName"`
	DiskSerial      string   `json:"DiskSerial"`
	DiskSize        uint64   `json:"DiskSize"`
	BusType         string   `json:"BusType"`
	PartitionStyle  string   `json:"PartitionStyle"`
	Size            uint64   `json:"Size"`
	DriveLetter     string   `json:"DriveLetter"`
	FileSystem      string   `json:"FileSystem"`
	FreeSpace       uint64   `json:"FreeSpace"`
	VolumePath      string   `json:"VolumePath"`
	IsSystem        bool     `json:"IsSystem"`
	IsWindowsDisk   bool     `json:"IsWindowsDisk"`
	DiskVolumes     []string `json:"DiskVolumes"`
}

type volumeInfo struct {
	key        string
	fileSystem string
	total      uint64
	free       uint64
}

type uploadPlan struct {
	source      string
	destination string
	exists      bool
}

const powershellEFIPartitionQuery = `
$ErrorActionPreference = 'Stop'
$systemDriveLetter = ''
if ($env:SystemDrive) { $systemDriveLetter = $env:SystemDrive.TrimEnd(':') }
$systemDisk = -1
if ($systemDriveLetter) {
    try {
        $systemPartition = Get-Partition -DriveLetter $systemDriveLetter -ErrorAction Stop
        $systemDisk = [int]$systemPartition.DiskNumber
    } catch { $systemDisk = -1 }
}
$partitions = @(Get-Partition | Where-Object { $_.GptType -eq '{c12a7328-f81f-11d2-ba4b-00a0c93ec93b}' })
$items = @($partitions | ForEach-Object {
    $disk = Get-Disk -Number $_.DiskNumber -ErrorAction SilentlyContinue
    $volume = Get-Volume -Partition $_ -ErrorAction SilentlyContinue
    $volumePath = [string]$volume.Path
    if (-not $volumePath) {
        $volumePath = [string]($_.AccessPaths | Where-Object { $_ -like '\\?\Volume{*}' } | Select-Object -First 1)
    }
    $volumeTexts = @()
    foreach ($sibling in @(Get-Partition -DiskNumber $_.DiskNumber -ErrorAction SilentlyContinue)) {
        if ($sibling.DriveLetter) {
            $siblingVolume = Get-Volume -Partition $sibling -ErrorAction SilentlyContinue
            $label = ''
            if ($siblingVolume -and $siblingVolume.FileSystemLabel) { $label = [string]$siblingVolume.FileSystemLabel }
            $entry = ([string]$sibling.DriveLetter) + ':'
            if ($label) { $entry = $entry + ' ' + $label }
            if ($sibling.DriveLetter -eq $systemDriveLetter) { $entry = $entry + ' (系统盘)' }
            $volumeTexts += $entry
        }
    }
    [PSCustomObject]@{
        DiskNumber = [int]$_.DiskNumber
        PartitionNumber = [int]$_.PartitionNumber
        DiskName = [string]$disk.FriendlyName
        DiskSerial = [string]$disk.SerialNumber
        DiskSize = [uint64]$disk.Size
        BusType = [string]$disk.BusType
        PartitionStyle = [string]$disk.PartitionStyle
        Size = [uint64]$_.Size
        DriveLetter = [string]$_.DriveLetter
        FileSystem = [string]$volume.FileSystem
        FreeSpace = [uint64]$volume.SizeRemaining
        VolumePath = $volumePath
        IsSystem = [bool]$_.IsSystem
        IsWindowsDisk = ([int]$_.DiskNumber -eq $systemDisk)
        DiskVolumes = @($volumeTexts)
    }
})
ConvertTo-Json -InputObject @($items) -Compress -Depth 5
`

func enumerateEFIPartitions() ([]efiPartition, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", powershellEFIPartitionQuery)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	output, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return nil, fmt.Errorf("检测 EFI 分区超时")
	}
	if err != nil {
		detail := strings.TrimSpace(decodeOEMOutput(output))
		if detail != "" {
			return nil, fmt.Errorf("检测 EFI 分区失败：%s", detail)
		}
		return nil, fmt.Errorf("检测 EFI 分区失败：%w", err)
	}

	text := strings.TrimSpace(decodeOEMOutput(output))
	if text == "" || text == "null" {
		return []efiPartition{}, nil
	}
	var partitions []efiPartition
	if err := json.Unmarshal([]byte(text), &partitions); err != nil {
		return nil, fmt.Errorf("无法解析 EFI 分区信息：%w", err)
	}
	return partitions, nil
}

func (partition efiPartition) summary() string {
	name := strings.TrimSpace(partition.DiskName)
	if name == "" {
		name = "未知磁盘型号"
	}
	volumes := "该盘无盘符"
	if len(partition.DiskVolumes) > 0 {
		volumes = "该盘 " + strings.Join(partition.DiskVolumes, ", ")
	}
	state := "EFI 未挂载"
	if partition.DriveLetter != "" {
		state = "EFI 盘符 " + strings.ToUpper(partition.DriveLetter) + ":"
	}
	if partition.IsSystem {
		state += " · 当前系统"
	}
	return fmt.Sprintf("磁盘 %d · 分区 %d · %s · %s · %s · %s", partition.DiskNumber, partition.PartitionNumber, name, volumes, formatBytes(partition.Size), state)
}

func (partition efiPartition) details() string {
	name := strings.TrimSpace(partition.DiskName)
	if name == "" {
		name = "未知磁盘型号"
	}
	busType := partition.BusType
	if busType == "" {
		busType = "未知接口"
	}
	style := partition.PartitionStyle
	if style == "" {
		style = "未知"
	}
	serial := strings.TrimSpace(partition.DiskSerial)
	if serial == "" {
		serial = "未提供"
	}
	volumes := "无带盘符的卷"
	if len(partition.DiskVolumes) > 0 {
		volumes = strings.Join(partition.DiskVolumes, "、")
	}
	fileSystem := partition.FileSystem
	if fileSystem == "" {
		fileSystem = "未知格式"
	}
	efiState := "未挂载"
	if partition.DriveLetter != "" {
		efiState = "已有盘符 " + strings.ToUpper(partition.DriveLetter) + ":"
	}
	if partition.IsSystem {
		efiState += "，当前系统启动分区"
	}
	return fmt.Sprintf("磁盘 %d：%s\r\n磁盘容量 %s · 接口 %s · 分区表 %s · 序列号 %s\r\n该磁盘上的卷：%s\r\n所选 EFI 分区：分区 %d · %s · %s · %s",
		partition.DiskNumber, name, formatBytes(partition.DiskSize), busType, style, serial,
		volumes, partition.PartitionNumber, formatBytes(partition.Size), fileSystem, efiState)
}

func mountEFI(partition efiPartition, drive string) (string, error) {
	if partition.DriveLetter != "" {
		root := strings.ToUpper(strings.TrimSpace(partition.DriveLetter)) + `:\`
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			return "", fmt.Errorf("分区已有盘符，但无法访问 %s", root)
		}
		return root, nil
	}

	drive = strings.ToUpper(strings.TrimSpace(drive))
	if len(drive) != 1 || drive[0] < 'D' || drive[0] > 'Z' {
		return "", fmt.Errorf("请选择 D 到 Z 之间的空闲盘符")
	}
	mask, _, callErr := getLogicalDrives.Call()
	if mask == 0 {
		return "", fmt.Errorf("无法读取当前盘符：%v", callErr)
	}
	if mask&(1<<uint(drive[0]-'A')) != 0 {
		return "", fmt.Errorf("盘符 %s: 已被占用，请选择其他盘符", drive)
	}

	arguments := []string{drive + ":"}
	if partition.VolumePath != "" {
		if !strings.HasPrefix(partition.VolumePath, `\\?\Volume{`) || !strings.HasSuffix(partition.VolumePath, `\`) {
			return "", fmt.Errorf("EFI 卷路径格式无效，已取消挂载")
		}
		arguments = append(arguments, partition.VolumePath)
	} else if partition.IsSystem {
		arguments = append(arguments, "/S")
	} else {
		return "", fmt.Errorf("未获得该 EFI 分区的卷路径，无法安全挂载")
	}

	cmd := exec.Command("mountvol.exe", arguments...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	output, err := cmd.CombinedOutput()
	if err != nil {
		detail := strings.TrimSpace(decodeOEMOutput(output))
		if detail != "" {
			return "", fmt.Errorf("mountvol 执行失败：%s", detail)
		}
		return "", fmt.Errorf("mountvol 执行失败：%w", err)
	}

	root := drive + `:\`
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("EFI 分区已执行挂载，但无法访问 %s", root)
	}
	return root, nil
}

func queryVolumeInfo(root string, partition efiPartition) volumeInfo {
	info := volumeInfo{
		key:        strings.ToLower(strings.TrimSpace(partition.VolumePath)),
		fileSystem: partition.FileSystem,
		total:      partition.Size,
		free:       partition.FreeSpace,
	}
	if info.key == "" {
		info.key = fmt.Sprintf("disk-%d-partition-%d", partition.DiskNumber, partition.PartitionNumber)
	}

	rootText := syscall.StringToUTF16Ptr(root)
	volumeName := make([]uint16, 261)
	fileSystemName := make([]uint16, 261)
	var serial uint32
	result, _, _ := getVolumeInformation.Call(
		uintptr(unsafe.Pointer(rootText)),
		uintptr(unsafe.Pointer(&volumeName[0])),
		uintptr(len(volumeName)),
		uintptr(unsafe.Pointer(&serial)),
		0,
		0,
		uintptr(unsafe.Pointer(&fileSystemName[0])),
		uintptr(len(fileSystemName)),
	)
	if result != 0 {
		info.key += fmt.Sprintf("|volume-%08X", serial)
		info.fileSystem = syscall.UTF16ToString(fileSystemName)
	}

	var available, total, free uint64
	if result, _, _ := getDiskFreeSpaceEx.Call(
		uintptr(unsafe.Pointer(rootText)),
		uintptr(unsafe.Pointer(&available)),
		uintptr(unsafe.Pointer(&total)),
		uintptr(unsafe.Pointer(&free)),
	); result != 0 {
		info.total = total
		info.free = free
	}
	return info
}

func decodeOEMOutput(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	size, _, _ := multiByteToWideChar.Call(1, 0, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), 0, 0)
	if size == 0 {
		return string(data)
	}
	buffer := make([]uint16, size)
	written, _, _ := multiByteToWideChar.Call(1, 0, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), uintptr(unsafe.Pointer(&buffer[0])), size)
	if written == 0 {
		return string(data)
	}
	return syscall.UTF16ToString(buffer)
}

func prepareUpload(root, source, target string) (uploadPlan, error) {
	if root == "" {
		return uploadPlan{}, fmt.Errorf("请先选择并挂载 EFI 分区")
	}
	source = strings.TrimSpace(source)
	if source == "" {
		return uploadPlan{}, fmt.Errorf("请选择要上传的文件夹")
	}
	absoluteSource, err := filepath.Abs(source)
	if err != nil {
		return uploadPlan{}, fmt.Errorf("无法解析来源路径：%w", err)
	}
	absoluteSource = filepath.Clean(absoluteSource)
	if filepath.Dir(absoluteSource) == absoluteSource {
		return uploadPlan{}, fmt.Errorf("不能选择磁盘根目录作为上传来源")
	}
	info, err := os.Lstat(absoluteSource)
	if err != nil {
		return uploadPlan{}, fmt.Errorf("无法读取来源文件夹：%w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return uploadPlan{}, fmt.Errorf("来源必须是普通文件夹，不能是符号链接或联接点")
	}
	if inside, _ := pathWithin(root, absoluteSource); inside {
		return uploadPlan{}, fmt.Errorf("来源文件夹不能位于已挂载的 EFI 分区内")
	}

	targetDirectory, err := resolveEFIPath(root, target, true)
	if err != nil {
		return uploadPlan{}, fmt.Errorf("上传目标无效：%w", err)
	}
	destination := filepath.Join(targetDirectory, filepath.Base(absoluteSource))
	if inside, _ := pathWithin(root, destination); !inside {
		return uploadPlan{}, fmt.Errorf("上传目标越出了 EFI 分区")
	}
	if inside, _ := pathWithin(absoluteSource, destination); inside {
		return uploadPlan{}, fmt.Errorf("上传目标不能位于来源文件夹内")
	}

	plan := uploadPlan{source: absoluteSource, destination: destination}
	if destinationInfo, statErr := os.Stat(destination); statErr == nil {
		if !destinationInfo.IsDir() {
			return uploadPlan{}, fmt.Errorf("上传目标已被同名文件占用：%s", destination)
		}
		plan.exists = true
	} else if !os.IsNotExist(statErr) {
		return uploadPlan{}, fmt.Errorf("无法检查上传目标：%w", statErr)
	}
	return plan, nil
}

func resolveEFIPath(root, relative string, allowRoot bool) (string, error) {
	if root == "" {
		return "", fmt.Errorf("请先选择并挂载 EFI 分区")
	}
	relative = strings.TrimSpace(relative)
	if relative == "" || relative == "." {
		if allowRoot {
			return filepath.Clean(root), nil
		}
		return "", fmt.Errorf("路径不能为空")
	}
	if strings.ContainsRune(relative, '\x00') {
		return "", fmt.Errorf("路径包含无效字符")
	}
	if filepath.IsAbs(relative) || filepath.VolumeName(relative) != "" || relative[0] == '\\' || relative[0] == '/' {
		return "", fmt.Errorf("请输入相对于 EFI 根目录的路径")
	}
	cleaned := filepath.Clean(relative)
	if cleaned == ".." || strings.HasPrefix(cleaned, `..\`) || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("路径不能包含越出 EFI 根目录的跳转")
	}
	fullPath := filepath.Join(root, cleaned)
	inside, err := pathWithin(root, fullPath)
	if err != nil || !inside {
		return "", fmt.Errorf("路径越出了 EFI 根目录")
	}
	if !allowRoot && cleaned == "." {
		return "", fmt.Errorf("不能选择 EFI 根目录")
	}
	return fullPath, nil
}

func pathWithin(root, path string) (bool, error) {
	relative, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	if err != nil {
		return false, err
	}
	if relative == "." {
		return true, nil
	}
	inside := relative != ".." && !strings.HasPrefix(relative, `..\`) && !strings.HasPrefix(relative, "../") && !filepath.IsAbs(relative)
	return inside, nil
}

func copyFolder(source, destination string) (int, int64, error) {
	fileCount := 0
	var totalBytes int64
	err := filepath.WalkDir(source, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		targetPath := destination
		if relative != "." {
			targetPath = filepath.Join(destination, relative)
		}
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("读取 %s 失败：%w", path, err)
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("不支持符号链接或联接点：%s", path)
		}
		if entry.IsDir() {
			if err := os.MkdirAll(targetPath, 0o755); err != nil {
				return fmt.Errorf("创建目录 %s 失败：%w", targetPath, err)
			}
			return nil
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("不支持非常规文件：%s", path)
		}
		written, err := copyFile(path, targetPath)
		fileCount++
		totalBytes += written
		return err
	})
	return fileCount, totalBytes, err
}

func copyFile(source, destination string) (int64, error) {
	input, err := os.Open(source)
	if err != nil {
		return 0, fmt.Errorf("打开文件 %s 失败：%w", source, err)
	}
	output, err := os.OpenFile(destination, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		input.Close()
		return 0, fmt.Errorf("写入文件 %s 失败：%w", destination, err)
	}
	written, copyErr := io.Copy(output, input)
	outputCloseErr := output.Close()
	inputCloseErr := input.Close()
	if copyErr != nil {
		return written, fmt.Errorf("复制文件 %s 失败：%w", source, copyErr)
	}
	if outputCloseErr != nil {
		return written, fmt.Errorf("保存文件 %s 失败：%w", destination, outputCloseErr)
	}
	if inputCloseErr != nil {
		return written, fmt.Errorf("关闭文件 %s 失败：%w", source, inputCloseErr)
	}
	return written, nil
}

func deleteUploadedFolder(root, relative string) (string, error) {
	fullPath, err := resolveEFIPath(root, relative, false)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(fullPath)
	if err != nil {
		return "", fmt.Errorf("无法读取待删除文件夹：%w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("只能删除已上传的普通文件夹，不能删除文件或链接")
	}
	if err := os.RemoveAll(fullPath); err != nil {
		return "", fmt.Errorf("删除文件夹失败：%w", err)
	}
	return fullPath, nil
}

func formatBytes(value uint64) string {
	const unit = 1024
	if value < unit {
		return fmt.Sprintf("%d B", value)
	}
	divisor, exponent := uint64(unit), 0
	for value/divisor >= unit && exponent < 5 {
		divisor *= unit
		exponent++
	}
	return fmt.Sprintf("%.1f %cB", float64(value)/float64(divisor), "KMGTPE"[exponent])
}
