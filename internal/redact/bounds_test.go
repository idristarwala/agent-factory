package redact

import (
	"math"
	"strings"
	"testing"
)

func TestStreamRedactorBoundsAnUnclosedPEMBlock(t *testing.T) {
	for _, header := range []string{"-----BEGIN PRIVATE KEY-----\n", "-----BEGIN and then ordinary prose "} {
		r := NewStreamRedactor()
		var out strings.Builder
		out.WriteString(r.Write("before " + header))
		for i := 0; i < 400; i++ {
			out.WriteString(r.Write(strings.Repeat("MIIEvQIB", 64) + "\n"))
			if r.buf.Len() > maxPEMHold+1024 {
				t.Fatalf("%q: buffer grew to %d bytes", header, r.buf.Len())
			}
		}
		out.WriteString(r.Flush())
		got := out.String()
		if !strings.HasPrefix(got, "before ") {
			t.Fatalf("%q: text before the block was lost: %.60q", header, got)
		}
		if strings.Contains(header, "PRIVATE") && strings.Contains(got, "MIIEvQIB") {
			t.Fatalf("private key content leaked once the block passed the cap")
		}
		if !strings.Contains(header, "PRIVATE") && !strings.Contains(got, "ordinary prose") {
			t.Fatalf("ordinary text after a partial BEGIN line was dropped")
		}
	}
}

func TestStreamRedactorResumesAfterAnOversizedPEMBlock(t *testing.T) {
	text := "-----BEGIN PRIVATE KEY-----\n" + strings.Repeat("QUJDREVGR0hJSktM\n", 2000) + "-----END PRIVATE KEY----- after the key"
	for _, size := range []int{7, 1000, len(text)} {
		r := NewStreamRedactor()
		var out strings.Builder
		for i := 0; i < len(text); i += size {
			out.WriteString(r.Write(text[i:min(i+size, len(text))]))
		}
		out.WriteString(r.Flush())
		if got := out.String(); got != "[redacted] after the key" {
			t.Fatalf("chunk %d: got %.120q", size, got)
		}
	}
}

func TestUnencodableValuesAreHandled(t *testing.T) {
	type holder struct {
		Run   func()
		Note  string `json:"note"`
		Score float64
	}
	loop := map[string]any{}
	loop["self"] = []map[string]any{loop}
	for name, v := range map[string]any{
		"function": func() {}, "channel": make(chan int), "nan": math.NaN(),
		"nan map": map[string]float64{"score": math.NaN()}, "function slice": []func(){nil},
		"struct": holder{Run: func() {}}, "pointer": &holder{Score: math.NaN()}, "loop": []map[string]any{loop},
	} {
		if ContainsSecret(v, "") {
			t.Errorf("%s: reported a secret", name)
		}
		_ = Scan(v)
		_ = Value(v)
	}
	secret := holder{Run: func() {}, Note: "use sk-abcdefghijklmnop"}
	if !ContainsSecret(secret, "") || !ScanFound(secret) {
		t.Fatal("a secret next to a function was missed")
	}
	if got := stringify(Value(secret)); strings.Contains(got, "sk-abc") {
		t.Fatalf("a secret next to a function was kept: %s", got)
	}
}

func TestDetectedTokensAreAlsoScrubbed(t *testing.T) {
	for name, secret := range map[string]string{
		"slack":       "xoxb-1234567890-abcdefghij",
		"github pat":  "github_pat_11ABCDEFG0abcdefghijklmnop",
		"aws secret":  "aws_secret_access_key = wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		"redis":       "redis://:hunter2hunter2@cache:6379",
		"cut off key": "-----BEGIN RSA PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASC\nAbCd",
	} {
		text := "value: " + secret + " ."
		if !ScanFound(text) || !ContainsSecret(text, "") {
			t.Errorf("%s: not detected", name)
		}
		r := NewStreamRedactor()
		var out strings.Builder
		for _, ch := range text {
			out.WriteString(r.Write(string(ch)))
		}
		out.WriteString(r.Flush())
		for where, got := range map[string]string{
			"text": Text(text), "value": stringify(Value(map[string]any{"rows": []map[string]string{{"note": text}}})),
			"stream": out.String(),
		} {
			for _, part := range []string{"1234567890-abc", "11ABCDEFG0", "wJalrXUtn", "hunter2", "MIIEvQ", "AbCd"} {
				if strings.Contains(got, part) {
					t.Errorf("%s: %s kept %q in %q", name, where, part, got)
				}
			}
		}
	}
}

func TestRegisteredSecretsAreDetected(t *testing.T) {
	const lease = "plainlookingleasevalue"
	value := map[string]any{"rows": []string{"uses " + lease}}
	if ScanFound(value) || ContainsSecret(value, "") {
		t.Fatal("the value should look ordinary before it is registered")
	}
	Register(lease)
	t.Cleanup(func() { Unregister(lease) })
	if !ContainsSecret(value, "") {
		t.Fatal("ContainsSecret missed a registered secret")
	}
	found := Scan(value)
	if len(found) != 1 || found[0].Kind != "registered_secret" || found[0].Path != "rows[0]" {
		t.Fatalf("findings = %#v", found)
	}
}
