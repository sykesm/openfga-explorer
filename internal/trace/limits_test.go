package trace

import (
	"testing"
	"time"
)

// Every walk starts from the configured limits; unset ones keep the defaults.
func TestLimitsOptions(t *testing.T) {
	opt := Limits{MaxCalls: 900, MaxFanout: 40, ProbeLimit: 60, Timeout: 3 * time.Second}.Options()
	if opt.MaxCalls != 900 || opt.MaxFanout != 40 || opt.ProbeLimit != 60 || opt.Timeout != 3*time.Second {
		t.Errorf("configured limits not applied: %+v", opt)
	}
	def := DefaultOptions()
	if got := (Limits{}).Options(); got.MaxCalls != def.MaxCalls || got.MaxFanout != def.MaxFanout || got.ProbeLimit != def.ProbeLimit || got.Timeout != def.Timeout {
		t.Errorf("unset limits should keep the defaults: %+v", got)
	}
}
