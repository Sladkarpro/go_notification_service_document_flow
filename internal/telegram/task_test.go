package telegram

import (
	"bytes"
	"compress/zlib"
	"encoding/json"
	"html"
	"math/rand"
	"strings"
	"testing"
)

func TestRootTaskTarget(t *testing.T) {
	const path = "/projects/101/board-155/task-2120"
	for _, c := range []struct {
		typ, link string
		subtask   bool
		want      int64
	}{
		{"KANBAN_TASK_ASSIGNED", path, false, 2120},
		{"KANBAN_TASK_ASSIGNED", path, true, 0},
		{"KANBAN_SUBTASK_ASSIGNED", path, false, 0},
		{"DOCUMENT_INCOMING", path, false, 0},
		{"KANBAN_TASK_ASSIGNED", path + "?task=45", false, 0},
		{"KANBAN_TASK_ASSIGNED", "https://pulse.invalid" + path, false, 0},
	} {
		if got := rootTaskID(c.typ, c.link, c.subtask); got != c.want {
			t.Errorf("rootTaskID(%q, %q, %v) = %d; want %d", c.typ, c.link, c.subtask, got, c.want)
		}
	}
}

func TestTaskWidgetTelegramSizeLimits(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	sample := func(size int) string {
		s := make([]rune, size)
		for i := range s {
			s[i] = 0x10000 + rune(r.Intn(0x80000))
		}
		return string(s)
	}
	page := strings.NewReplacer("{{title}}", html.EscapeString(sample(250)), "{{board}}", html.EscapeString(sample(90))).Replace(taskHTML)
	var packed bytes.Buffer
	compressor, err := zlib.NewWriterLevel(&packed, zlib.BestCompression)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := compressor.Write([]byte(page)); err != nil {
		t.Fatal(err)
	}
	if err := compressor.Close(); err != nil {
		t.Fatal(err)
	}
	if packed.Len() > 4096 {
		t.Errorf("compressed task widget: %d bytes, max 4096", packed.Len())
	}
	result, err := json.Marshal(widgetState{
		Read: true, Task: &taskState{Title: strings.Repeat("&", 92), Column: strings.Repeat("<", 32), CanComplete: true},
		Error: "Не удалось открыть поле ответа. Попробуйте ещё раз.",
	})
	if err != nil || len(result) > 1024 {
		t.Errorf("widget response: %d bytes, max 1024, error %v", len(result), err)
	}
}
