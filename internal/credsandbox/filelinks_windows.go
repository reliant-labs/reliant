// Copyright (c) 2026 Reliant Labs

package credsandbox

import (
	"os"

	"golang.org/x/sys/windows"
)

// hasOtherLinks reports whether the open file f has another name too. One that
// cannot be asked counts as having one.
func hasOtherLinks(f *os.File) bool {
	var info windows.ByHandleFileInformation
	err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info)
	return err != nil || info.NumberOfLinks > 1
}
