package storage

import (
	"strings"

	"golang.org/x/sys/windows"
)

// DiskSpace reports capacity on the physical host filesystem.
func DiskSpace(path string) (Disk, error) {
	return diskSpaceWindows(path, windows.GetVolumeNameForVolumeMountPoint)
}

func diskSpaceWindows(path string, volumeNameForMountPoint func(*uint16, *uint16, uint32) error) (Disk, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return Disk{}, err
	}
	var available, total, free uint64
	if err := windows.GetDiskFreeSpaceEx(p, &available, &total, &free); err != nil {
		return Disk{Path: path}, err
	}
	d := Disk{Path: path, Available: available, Capacity: total}
	volumePath := make([]uint16, windows.MAX_PATH+1)
	if err := windows.GetVolumePathName(p, &volumePath[0], uint32(len(volumePath))); err == nil {
		volumeName := make([]uint16, windows.MAX_PATH+1)
		if err := volumeNameForMountPoint(&volumePath[0], &volumeName[0], uint32(len(volumeName))); err == nil {
			d.FilesystemID = windows.UTF16ToString(volumeName)
			return d, nil
		}
	}
	// SMB shares do not have volume GUIDs. Resolve mapped drives and directory
	// links to a UNC path when possible so they share an identity with UNC users.
	if h, err := windows.CreateFile(p, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0); err == nil {
		defer windows.CloseHandle(h)
		buf := make([]uint16, 32768)
		if n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0); err == nil && n < uint32(len(buf)) {
			d.FilesystemID = networkVolumeIdentity(windows.UTF16ToString(buf[:n]))
		}
	}
	if d.FilesystemID == "" {
		// A literal UNC path still identifies its share when resolving a handle
		// is not permitted (free-space queries need not grant file access).
		d.FilesystemID = networkVolumeIdentity(path)
	}
	// An empty identity explicitly means unknown. Keep the measured space:
	// callers must still enforce reserves, without assuming volume equivalence.
	return d, nil
}

func networkVolumeIdentity(path string) string {
	path = strings.ToLower(strings.ReplaceAll(path, "/", `\`))
	if strings.HasPrefix(path, `\\?\unc\`) {
		path = `\\` + strings.TrimPrefix(path, `\\?\unc\`)
	}
	if !strings.HasPrefix(path, `\\`) || strings.HasPrefix(path, `\\?\`) || strings.HasPrefix(path, `\\.\`) {
		return ""
	}
	parts := strings.SplitN(path[2:], `\`, 3)
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	return `unc:\\` + parts[0] + `\` + parts[1]
}
