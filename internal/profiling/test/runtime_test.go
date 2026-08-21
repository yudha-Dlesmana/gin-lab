package profiling_test

import (
	"runtime"
	runtimepprof "runtime/pprof"
	"testing"
	"time"

	"gin-boilerplate/internal/config"

	. "gin-boilerplate/internal/profiling"
)

const contentionHold = 20 * time.Millisecond

// mutexFraction reads the live fraction: a negative argument changes nothing and returns the
// rate already in force. There is no equivalent getter for the block profile rate, which is
// why the tests below reach for the recorded samples instead.
func mutexFraction() int { return runtime.SetMutexProfileFraction(-1) }

func blockRecords(t *testing.T) int {
	t.Helper()

	p := runtimepprof.Lookup("block")
	if p == nil {
		t.Fatal("no block profile registered")
	}

	return p.Count()
}

func contend() {
	gate := make(chan struct{})
	done := make(chan struct{})

	go func() {
		<-gate
		close(done)
	}()

	time.Sleep(contentionHold)
	gate <- struct{}{}
	<-done
}

func TestApplySwitchesTheMutexProfilerOnAndBackOff(t *testing.T) {
	t.Cleanup(func() { runtime.SetMutexProfileFraction(0) })

	Apply(config.ProfilingConfig{MutexProfileFraction: 5})
	if got := mutexFraction(); got != 5 {
		t.Fatalf("mutex profile fraction = %d, want 5: PPROF_MUTEX_PROFILE_FRACTION never "+
			"reached runtime.SetMutexProfileFraction", got)
	}

	Apply(config.ProfilingConfig{MutexProfileFraction: 0})
	if got := mutexFraction(); got != 0 {
		t.Errorf("mutex profile fraction = %d after being configured back to 0, want 0: Apply "+
			"only calls the setter for non-zero values, so a profiler switched on once can never "+
			"be switched off from config again", got)
	}
}

func TestApplySwitchesTheBlockProfilerOn(t *testing.T) {
	t.Cleanup(func() { runtime.SetBlockProfileRate(0) })

	Apply(config.ProfilingConfig{BlockProfileRate: 1})

	before := blockRecords(t)
	contend()

	if after := blockRecords(t); after <= before {
		t.Errorf("block profile holds %d records, held %d before %v of contention: "+
			"PPROF_BLOCK_PROFILE_RATE never reached runtime.SetBlockProfileRate, and /debug/pprof/"+
			"block stays a valid 200 with nothing in it", after, before, contentionHold)
	}
}

func TestApplyLeavesTheBlockProfilerOffByDefault(t *testing.T) {
	t.Cleanup(func() { runtime.SetBlockProfileRate(0) })

	Apply(config.ProfilingConfig{})

	before := blockRecords(t)
	contend()

	if after := blockRecords(t); after != before {
		t.Errorf("block profile grew from %d to %d records with PPROF_BLOCK_PROFILE_RATE unset: "+
			"the profiler is then on in every service that copies this repository, and "+
			"runtime.SetBlockProfileRate costs something for as long as it runs", before, after)
	}
}
