package selectivetesting

import (
	"flag"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"testing"

	"github.com/ezraisw/go-selectivetesting/internal/gittest"
)

// maxParallel limits how many tests run at the same time. Most of them hold a whole module in memory, with everything it
// depends on. On a machine with many processors, one test for each would need more than 10 GB.
const maxParallel = 6

func TestMain(m *testing.M) {
	// Collect garbage more often instead of using more, which matters most with -race.
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(5 << 30)
	}

	gittest.IgnoreUserConfig()

	flag.Parse()
	parallel := flag.Lookup("test.parallel")
	if parallel.Value.String() == strconv.Itoa(runtime.GOMAXPROCS(0)) { // The default.
		if err := parallel.Value.Set(strconv.Itoa(min(runtime.GOMAXPROCS(0), maxParallel))); err != nil {
			panic(err)
		}
	}
	os.Exit(m.Run())
}
