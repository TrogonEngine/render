package window

import "golang.org/x/sys/windows"

// ShowError shows a modal error dialog (MessageBoxW) and waits until it is
// closed, for failures that leave no window to report in, such as no
// usable GPU (§15.12).
func ShowError(title, text string) error {
	t, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return err
	}
	m, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return err
	}
	_, err = windows.MessageBox(0, m, t, windows.MB_OK|windows.MB_ICONERROR|windows.MB_SETFOREGROUND)
	return err
}
