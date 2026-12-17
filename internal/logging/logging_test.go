package logging

import (
	"bytes"
	"log"
	"strings"
	"testing"
)

// TestWritePreservesMessageText guards the regression where a one-character
// secret ("1") was registered for whole-message redaction, rewriting unrelated
// log content such as the path segment "tsub1" or the counter "pending=1".
func TestWritePreservesMessageText(t *testing.T) {
	var buf bytes.Buffer
	l := &Logger{level: Debug, out: log.New(&buf, "", log.LstdFlags)}

	l.Debugf("record result local=%s status=ok", `d:\apps\ftpup\test\update\tsub1\最浪漫的事 - 赵咏华.mp3`)
	l.Debugf("report idle wait idle=%s threshold=%s pending=%d", "4s", "30m0s", 1)

	out := buf.String()
	for _, want := range []string{"tsub1", "pending=1", "status=ok"} {
		if !strings.Contains(out, want) {
			t.Fatalf("log output lost %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "***") {
		t.Fatalf("log output was modified:\n%s", out)
	}
}
