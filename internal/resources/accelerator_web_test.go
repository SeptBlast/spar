package resources

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
)

// The web UI marks accelerator requests and limits with its own copy of the
// accelerator resource names (web/src/lib/accelerators.ts). This test keeps
// that copy equal to AcceleratorResources and the MIG prefix.
func TestWebAcceleratorListMatchesGo(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "lib", "accelerators.ts"))
	if err != nil {
		t.Fatalf("read web accelerator list: %v", err)
	}
	block := regexp.MustCompile(`(?s)ACCELERATOR_RESOURCES[^=]*=\s*\[(.*?)\]`).FindSubmatch(src)
	if block == nil {
		t.Fatal("ACCELERATOR_RESOURCES array not found in accelerators.ts")
	}
	var web []string
	for _, m := range regexp.MustCompile(`'([^']+)'`).FindAllSubmatch(block[1], -1) {
		web = append(web, string(m[1]))
	}
	var want []string
	for _, r := range AcceleratorResources {
		want = append(want, r.Name)
	}
	slices.Sort(web)
	slices.Sort(want)
	if !slices.Equal(web, want) {
		t.Errorf("web ACCELERATOR_RESOURCES = %v, want %v (resources.AcceleratorResources)", web, want)
	}
	prefix := regexp.MustCompile(`MIG_PREFIX\s*=\s*'([^']+)'`).FindSubmatch(src)
	if prefix == nil || string(prefix[1]) != migPrefix {
		t.Errorf("web MIG_PREFIX does not equal %q", migPrefix)
	}
}
