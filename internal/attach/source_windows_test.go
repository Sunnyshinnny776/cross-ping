package attach

import "testing"

func TestWindowsAttachmentPathForms(t *testing.T) {
	for _, path := range []string{`C:\Work\测试.txt`, `d:/work/report.txt`, `reports\day one.txt`, `..\work\note.txt`} {
		if !allowedSourcePath(path) {
			t.Errorf("rejected ordinary path %q", path)
		}
	}
	for _, path := range []string{
		`C:report.txt`, `\report.txt`, `\\server\share\report.txt`, `\\?\C:\work\report.txt`,
		`\\.\pipe\attachment`, `report.txt:other`, `sub:other\file.txt`, `C:\work\NUL.txt`,
		`C:\trailing.\report`, `C:\trailing \report`,
	} {
		if allowedSourcePath(path) {
			t.Errorf("accepted unsupported path %q", path)
		}
	}
}
