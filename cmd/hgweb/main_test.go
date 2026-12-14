package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestUsageAndInvalidInput(t *testing.T) {
	for _, test := range []struct {
		args []string
		code int
	}{
		{[]string{"check", "--help"}, 0}, {[]string{"check"}, 2},
		{[]string{"check", "-episodes", "missing/SECRET"}, 2},
		{[]string{"check", "--SECRET"}, 2},
	} {
		var out, errs bytes.Buffer
		code := run(context.Background(), test.args, &out, &errs)
		if code != test.code || out.Len() > 0 || strings.Contains(errs.String(), "SECRET") {
			t.Fatalf("unexpected exit or output %d %q", code, errs.String())
		}
	}
}
