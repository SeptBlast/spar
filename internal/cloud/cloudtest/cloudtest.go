// Package cloudtest puts the fake aws, gcloud and az of test/testdata/cloudcli
// on PATH and scripts their answers.
package cloudtest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Fake is one test's set of fake command-line tools.
type Fake struct {
	t   testing.TB
	dir string
}

// New replaces PATH with the fakes (and the system tools their script needs)
// for the rest of the test. It clears AWS_PROFILE.
func New(t *testing.T) *Fake {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs /bin/sh")
	}
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	bin := filepath.Join(filepath.Dir(file), "..", "..", "..", "test", "testdata", "cloudcli")
	dir := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")
	t.Setenv("SPAR_FAKE_CLOUD", dir)
	t.Setenv("AWS_PROFILE", "")
	return &Fake{t: t, dir: dir}
}

var unsafe = regexp.MustCompile(`[^A-Za-z0-9.=-]`)

func (f *Fake) write(command, kind, content string) {
	f.t.Helper()
	name := filepath.Join(f.dir, unsafe.ReplaceAllString(command, "_")+kind)
	require.NoError(f.t, os.WriteFile(name, []byte(content), 0o600))
}

// Out makes command (such as "aws configure list-profiles") print stdout.
func (f *Fake) Out(command, stdout string) { f.write(command, ".out", stdout) }

// Fail makes command print stderr and exit with status code.
func (f *Fake) Fail(command, stderr string, code int) {
	f.write(command, ".err", stderr)
	f.write(command, ".exit", strconv.Itoa(code))
}

// Hang makes command take that many seconds before answering.
func (f *Fake) Hang(command string, seconds int) {
	f.write(command, ".sleep", strconv.Itoa(seconds))
}

// ChildPID is the process a hanging command started, 0 before it has.
func (f *Fake) ChildPID() int {
	b, err := os.ReadFile(filepath.Join(f.dir, "childpid"))
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 0
	}
	return pid
}

// Calls returns every command run so far, each as its argument vector.
func (f *Fake) Calls() [][]string {
	f.t.Helper()
	b, err := os.ReadFile(filepath.Join(f.dir, "calls"))
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(f.t, err)
	var out [][]string
	for record := range strings.SplitSeq(strings.TrimSuffix(string(b), "\x01"), "\x01") {
		out = append(out, strings.Split(strings.TrimSuffix(record, "\x00"), "\x00"))
	}
	return out
}

// CA returns a throwaway CA certificate in PEM.
func CA(t testing.TB) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test-ca"}, IsCA: true,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}
