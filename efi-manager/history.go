//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type uploadedFolder struct {
	VolumeKey    string    `json:"volumeKey"`
	RelativePath string    `json:"relativePath"`
	Source       string    `json:"source"`
	UploadedAt   time.Time `json:"uploadedAt"`
}

func loadUploadHistory() ([]uploadedFolder, error) {
	path, err := uploadHistoryPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取上传记录失败：%w", err)
	}
	var records []uploadedFolder
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, fmt.Errorf("上传记录格式无效：%w", err)
	}
	return records, nil
}

func saveUploadHistory(records []uploadedFolder) error {
	path, err := uploadHistoryPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("创建上传记录目录失败：%w", err)
	}
	data, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return fmt.Errorf("整理上传记录失败：%w", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("保存上传记录失败：%w", err)
	}
	return nil
}

func uploadHistoryPath() (string, error) {
	directory, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("无法确定本机上传记录位置：%w", err)
	}
	return filepath.Join(directory, "EFIManager", "uploaded-folders.json"), nil
}

func sameVolumeAndPath(record uploadedFolder, volumeKey, relativePath string) bool {
	return record.VolumeKey == volumeKey &&
		strings.EqualFold(filepath.Clean(record.RelativePath), filepath.Clean(relativePath))
}
