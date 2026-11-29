package runner

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// Fingerprint identifies a failure without depending on source line numbers.
func Fingerprint(checkName string, f Failure) string {
	firstLine, _, _ := strings.Cut(f.Message, "\n")
	parts := []string{checkName, f.File, f.Symbol, firstLine}
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])[:12]
}
