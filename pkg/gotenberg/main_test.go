package gotenberg

import (
	"os"
	"testing"
)

// TestMain drops the environment but for what the tests need to run: an
// environment variable overrides its flag, even empty, and the Makefile exports
// one for each flag.
func TestMain(m *testing.M) {
	kept := make(map[string]string)
	for _, name := range []string{"PATH", "HOME", "TMPDIR"} {
		if value, ok := os.LookupEnv(name); ok {
			kept[name] = value
		}
	}

	os.Clearenv()
	for name, value := range kept {
		err := os.Setenv(name, value)
		if err != nil {
			panic(err)
		}
	}

	os.Exit(m.Run())
}
