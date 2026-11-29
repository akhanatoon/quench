package kyaml

import "testing"

func TestK(t *testing.T) {
	if K() != 2 {
		t.Fatal("bad")
	}
}
