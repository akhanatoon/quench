package runner

import "testing"

func TestFingerprint(t *testing.T) {
	f := Failure{File: " src/a.go ", Symbol: "TestOne", Message: " broken \nextra", Line: 4, Column: 2}
	got := Fingerprint(" test ", f)
	if len(got) != 12 || got != Fingerprint("test", f) {
		t.Fatalf("unstable fingerprint: %q", got)
	}
	f.Line, f.Column = 99, 10
	if got != Fingerprint("test", f) {
		t.Fatal("location changed fingerprint")
	}
	f.Symbol = "TestTwo"
	if got == Fingerprint("test", f) {
		t.Fatal("test name did not change fingerprint")
	}
}
