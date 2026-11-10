package main

import (
	"testing"

	"harbor/internal/agent/platform"
)

func TestHelperNonceIsReadFromTheArguments(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, ""},
		{[]string{}, ""},
		{[]string{platform.HelperNonceFlag + "abc123"}, "abc123"},
		{[]string{"--other", platform.HelperNonceFlag + "x"}, "x"},
		{[]string{"nonce=abc"}, ""},
		{[]string{platform.HelperNonceFlag}, ""},
	} {
		if got := helperNonce(c.args); got != c.want {
			t.Errorf("helperNonce(%q) = %q, want %q", c.args, got, c.want)
		}
	}
}
