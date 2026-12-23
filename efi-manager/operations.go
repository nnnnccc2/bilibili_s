//go:build windows

package main

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

type uploadPlan struct {
	source      string
	destination string
	exists      bool
}

func mountEFI(drive string) (string, error) {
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

	cmd := exec.Command("mountvol.exe", drive+":", "/S")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000,
	}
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

func decodeOEMOutput(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	size, _, _ := multiByteToWideChar.Call(
		1,
		0,
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)),
		0,
		0,
	)
	if size == 0 {
		return string(data)
	}
	buffer := make([]uint16, size)
	written, _, _ := multiByteToWideChar.Call(
		1,
		0,
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)),
		uintptr(unsafe.Pointer(&buffer[0])),
		size,
	)
	if written == 0 {
		return string(data)
	}
	return syscall.UTF16ToString(buffer)
}

func prepareUpload(root, source, target string) (uploadPlan, error) {
	if root == "" {
		return uploadPlan{}, fmt.Errorf("请先挂载 EFI 分区")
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
		return "", fmt.Errorf("请先挂载 EFI 分区")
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
		if err != nil {
			return err
		}
		return nil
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

func deleteEFIFile(root, relative string) (string, error) {
	if root == "" {
		return "", fmt.Errorf("请先挂载 EFI 分区")
	}
	fullPath, err := resolveEFIPath(root, relative, false)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(fullPath)
	if err != nil {
		return "", fmt.Errorf("无法读取待删除文件：%w", err)
	}
	if info.IsDir() || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("只能删除 EFI 分区内的普通文件，不能删除目录或链接")
	}
	if err := os.Chmod(fullPath, 0o666); err != nil {
		return "", fmt.Errorf("无法清除文件只读属性：%w", err)
	}
	if err := os.Remove(fullPath); err != nil {
		return "", fmt.Errorf("删除失败：%w", err)
	}
	return fullPath, nil
}
