package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, tc := range []struct {
		args             []string
		code             int
		out, diagnostics string
	}{
		{[]string{"help"}, 0, "baize new", ""},
		{[]string{"version"}, 0, "baize ", ""},
		{[]string{"new", "--help"}, 0, "", "nats-consumer:<实例>"},
		{[]string{"new"}, 2, "", "用法"},
		{[]string{"new", "vendor"}, 1, "", "项目名"},
		{[]string{"new", "--resource", "nats:orders", "--service", "nats-consumer:other", "shop"}, 1, "", "需要 --resource nats:other"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			var out, diagnostics bytes.Buffer
			code := run(t.Context(), tc.args, &out, &diagnostics)
			if code != tc.code || !strings.Contains(out.String(), tc.out) || !strings.Contains(diagnostics.String(), tc.diagnostics) {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), diagnostics.String())
			}
		})
	}
}
