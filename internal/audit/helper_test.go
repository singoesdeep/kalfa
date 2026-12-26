package audit

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// helperEnv makes the re-executed test binary a stub command instead of
// running the tests. The commands under test inherit it.
const helperEnv = "KALFA_AUDIT_TEST_HELPER"

var testBinary string

func TestMain(m *testing.M) {
	if os.Getenv(helperEnv) != "" {
		os.Exit(stub(os.Args[1:]))
	}
	abs, err := filepath.Abs(os.Args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	testBinary = abs
	os.Exit(m.Run())
}

// stub does what its arguments say, in order.
func stub(args []string) int {
	for _, arg := range args {
		name, value, _ := strings.Cut(arg, "=")
		switch name {
		case "say":
			fmt.Println(value)
		case "err":
			fmt.Fprintln(os.Stderr, value)
		case "split":
			// One line in two writes, far enough apart to be two chunks.
			half := len(value) / 2
			fmt.Print(value[:half])
			time.Sleep(200 * time.Millisecond)
			fmt.Println(value[half:])
		case "mark":
			// A line in a file for each time the stub ran.
			f, err := os.OpenFile(value, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
			if err != nil {
				return 2
			}
			fmt.Fprintln(f, "ran")
			f.Close()
		case "flaky":
			// Passes until the file exists, which it makes.
			if _, err := os.Stat(value); err == nil {
				fmt.Println("--- FAIL: TestFlaky (0.00s)")
				// More than a tail holds.
				fmt.Println(strings.Repeat("filler\n", 1000))
				return 1
			}
			if err := os.WriteFile(value, nil, 0o644); err != nil {
				return 2
			}
		case "env":
			for _, entry := range offlineEnv {
				key, _, _ := strings.Cut(entry, "=")
				fmt.Println(key + "=" + os.Getenv(key))
			}
		case "hang":
			time.Sleep(60 * time.Second)
		case "exit":
			code, err := strconv.Atoi(value)
			if err != nil {
				return 2
			}
			return code
		default:
			return 2
		}
	}
	return 0
}

// stubCommand is a command line that runs the stub with args.
func stubCommand(t *testing.T, args ...string) string {
	t.Helper()
	t.Setenv(helperEnv, "1")
	command := `"` + testBinary + `"`
	for _, arg := range args {
		command += ` "` + arg + `"`
	}
	return command
}

// stubOnPath puts the stub on PATH as a program called name.
func stubOnPath(t *testing.T, name string) {
	t.Helper()
	t.Setenv(helperEnv, "1")
	dir := tempDir(t)
	src, err := os.Open(testBinary)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := os.OpenFile(filepath.Join(dir, name+filepath.Ext(testBinaryName())), os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		t.Fatal(err)
	}
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// testBinaryName ends in .exe on Windows only: elsewhere it is audit.test,
// whose extension means nothing.
func testBinaryName() string {
	if strings.HasSuffix(testBinary, ".exe") {
		return testBinary
	}
	return ""
}

// tempDir is removed on a best effort: on Windows a killed stub can hold it
// for a moment.
func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "kalfa-audit-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}
