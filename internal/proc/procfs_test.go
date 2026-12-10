package proc

import (
	"reflect"
	"testing"
)

// Parsing of the Linux /proc files, on every platform.
func TestParseProcfs(t *testing.T) {
	// The command name may contain spaces and parentheses; fields count from after the last ")".
	line := "4242 (a (we) ird) S 77 4242 4242 34817 4242 4194560 100 0 0 0 1 2 0 0 20 0 1 0 123456 1000 5\n"
	if stat, ok := parseStat(line); !ok || stat.parent != 77 || stat.ttyNr != 34817 || stat.startTicks != 123456 {
		t.Errorf("parseStat = %+v, %v", stat, ok)
	}
	for _, bad := range []string{"", "4242 (x S 77", "4242 (x) S 77 1 1 0", "4242 (x) S p 4242 4242 0 4242 0 0 0 0 0 0 0 0 0 20 0 1 0 5 1"} {
		if stat, ok := parseStat(bad); ok {
			t.Errorf("parseStat(%q) = %+v", bad, stat)
		}
	}

	if seconds, ok := parseBootTime("cpu  1 2 3\nintr 5\nbtime 1700000000\nprocesses 9\n"); !ok || seconds != 1700000000 {
		t.Errorf("parseBootTime = %d, %v", seconds, ok)
	}
	if _, ok := parseBootTime("cpu 1\n"); ok {
		t.Error("parseBootTime without btime")
	}

	if argv, ok := splitCmdline([]byte("/opt/my tools/claude\x00--resume\x00two words\x00")); !ok ||
		!reflect.DeepEqual(argv, []string{"/opt/my tools/claude", "--resume", "two words"}) {
		t.Errorf("splitCmdline = %q, %v", argv, ok)
	}
	if _, ok := splitCmdline(nil); ok {
		t.Error("an empty command line should be unknown")
	}

	device := func(major, minor int64) int64 { return minor&0xff | major<<8 | (minor&^0xff)<<12 }
	for nr, want := range map[int64]string{
		0: "", device(136, 1): "pts/1", device(136, 300): "pts/300", device(137, 5): "pts/261",
		device(143, 0): "pts/1792", device(4, 2): "tty2", device(5, 1): "", device(144, 0): "",
	} {
		if got := ttyName(nr); got != want {
			t.Errorf("ttyName(%d) = %q, want %q", nr, got, want)
		}
	}
}
