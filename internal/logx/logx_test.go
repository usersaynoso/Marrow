package logx

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestRedact(t *testing.T) {
	RegisterSecret("s3cr3t-registered-value")
	cases := map[string]string{
		"GET http://idx/api?t=search&apikey=abcdef123456&q=x":             "abcdef123456",
		`{"api_key":"zzzTOPzzz","name":"n"}`:                              "zzzTOPzzz",
		"Authorization: Bearer abc.def.ghi":                               "abc.def.ghi",
		"http://user:hunter22@host/path":                                  "hunter22", // secret-scan: allow (made-up value for the redaction test)
		"cloudflared tunnel run --token eyJhIjoiYWJjZGVmZ2hpamtsbW5vcCJ9": "eyJhIjoiYWJjZGVmZ2hpamtsbW5vcCJ9",
		"value is s3cr3t-registered-value here":                           "s3cr3t-registered-value",
		"X-Api-Key: 0123456789abcdef":                                     "0123456789abcdef",
	}
	for in, leak := range cases {
		out := Redact(in)
		if strings.Contains(out, leak) {
			t.Errorf("leaked %q in %q", leak, out)
		}
	}
	if got := Redact("nothing secret here q=matrix"); got != "nothing secret here q=matrix" {
		t.Errorf("over-redacted: %q", got)
	}
}

func TestLoggerRedacts(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf, "debug", nil)
	l.Info("fetch http://x/?apikey=LEAKLEAK1", "err", errors.New("bad token=LEAKLEAK2"), "url", "http://a:LEAKLEAK3@h/") // secret-scan: allow (made-up values for the redaction test)
	for _, s := range []string{"LEAKLEAK1", "LEAKLEAK2", "LEAKLEAK3"} {
		if strings.Contains(buf.String(), s) {
			t.Errorf("log leaked %s: %s", s, buf.String())
		}
	}
}
