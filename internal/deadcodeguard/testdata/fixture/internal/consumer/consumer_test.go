package consumer

import (
	"testing"

	"deadcodeguardfixture/internal/phantom"
)

func TestReadTestOnly(t *testing.T) {
	if got := ReadTestOnly(phantom.Cross{TestOnly: "test injection"}); got != "test injection" {
		t.Fatal(got)
	}
}
