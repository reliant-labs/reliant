//go:build windows

package atomicfile

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Seams for the tests: the rights a private file gets, and those it has.
var (
	privateRights = currentUserOnly
	rightsOf      = func(h windows.Handle) (*windows.SECURITY_DESCRIPTOR, error) {
		return windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	}
)

// currentUserOnly gives the current user, SYSTEM and Administrators full
// access, and (P, protected) takes nothing over from the folder. It names the
// user, not the owner: a file an elevated process creates can belong to
// Administrators.
func currentUserOnly() (*windows.SECURITY_DESCRIPTOR, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return windows.SecurityDescriptorFromString("D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;" + user.User.Sid.String() + ")")
}

// createPrivate creates name limited to the current user. Where that is not
// possible it creates it all the same, and unprotected is the reason.
func createPrivate(name string, perm fs.FileMode) (f *os.File, unprotected, err error) {
	f, unprotected = createLimited(name, perm)
	if f != nil {
		return f, unprotected, nil
	}
	if errors.Is(unprotected, fs.ErrExist) {
		return nil, nil, unprotected
	}
	f, err = os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, perm)
	return f, unprotected, err
}

// createLimited creates name with the private rights from its first moment:
// set afterwards, they would not bind a process that had opened it by then.
// With both a file and an error, the file exists without the rights.
func createLimited(name string, perm fs.FileMode) (*os.File, error) {
	want, err := privateRights()
	if err != nil {
		return nil, err
	}
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: want}
	sa.Length = uint32(unsafe.Sizeof(sa))
	attrs := uint32(windows.FILE_ATTRIBUTE_NORMAL)
	if perm&0o200 == 0 {
		attrs = windows.FILE_ATTRIBUTE_READONLY
	}
	// Access, sharing and the reparse flag are those of os.OpenFile.
	h, err := windows.CreateFile(path, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		&sa, windows.CREATE_NEW, attrs|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	f := os.NewFile(uintptr(h), name)
	// A drive without access rights ignores the ones asked for, so read them back.
	got, err := rightsOf(h)
	if err != nil {
		return f, err
	}
	if !protected(got) || entries(got) != entries(want) {
		return f, errors.New("the drive did not keep the access rights")
	}
	return f, nil
}

func protected(sd *windows.SECURITY_DESCRIPTOR) bool {
	control, _, err := sd.Control()
	return err == nil && control&windows.SE_DACL_PROTECTED != 0
}

// entries are the access entries of sd, as text.
func entries(sd *windows.SECURITY_DESCRIPTOR) string {
	_, e, _ := strings.Cut(sd.String(), "(")
	return e
}

// hasOwnRights reports whether target takes no rights from its folder, as a
// private file does. Rights that cannot be read are none.
func hasOwnRights(target string) bool {
	sd, err := windows.GetNamedSecurityInfo(target, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	return err == nil && protected(sd)
}

// keepRights gives tmp the access rights that were set on target itself: an
// entry of its own, or a stop to inheritance. Rights that all come from the
// folder are nobody's choice for this file, and tmp stays limited.
func keepRights(tmp, target string) error {
	sd, err := windows.GetNamedSecurityInfo(target, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return nil //nolint:nilerr // no list of rights at all: nothing to keep
	}
	inherit := windows.SECURITY_INFORMATION(windows.UNPROTECTED_DACL_SECURITY_INFORMATION)
	own := protected(sd)
	if own {
		inherit = windows.PROTECTED_DACL_SECURITY_INFORMATION
	}
	for i := uint32(0); i < uint32(dacl.AceCount) && !own; i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return err
		}
		own = ace.Header.AceFlags&windows.INHERITED_ACE == 0
	}
	if !own {
		return nil
	}
	return windows.SetNamedSecurityInfo(tmp, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|inherit, nil, nil, dacl, nil)
}
