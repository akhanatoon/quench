// Command sleeper is a portable test helper for MCP concurrency tests.
//
//	sleeper <ms> [heartbeat-file]   sleep for ms, rewriting the heartbeat file every 50ms
//	sleeper mark <file>             write a marker file and exit
package main

import (
	"os"
	"strconv"
	"time"
)

func main() {
	if len(os.Args) >= 3 && os.Args[1] == "mark" {
		_ = os.WriteFile(os.Args[2], []byte("ran"), 0o644)
		return
	}
	ms := 0
	if len(os.Args) >= 2 {
		ms, _ = strconv.Atoi(os.Args[1])
	}
	deadline := time.Now().Add(time.Duration(ms) * time.Millisecond)
	for time.Now().Before(deadline) {
		if len(os.Args) >= 3 {
			_ = os.WriteFile(os.Args[2], []byte(strconv.FormatInt(time.Now().UnixNano(), 10)), 0o644)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
