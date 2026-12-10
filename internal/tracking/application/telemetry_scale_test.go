package application

import "testing"

func TestSignalPercent(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	cases := []struct {
		name     string
		protocol string
		raw      *float64
		want     *float64
	}{
		{"absent", "gt06", nil, nil},
		{"gt06 full bars", "gt06", f(4), f(100)},
		{"gt06 two bars", "GT06", f(2), f(50)},
		{"teltonika level 3", "teltonika", f(3), f(60)},
		{"dBm best", "h02", f(-51), f(100)},
		{"dBm mid", "h02", f(-82), f(50)},
		{"dBm below floor", "h02", f(-120), f(0)},
		{"csq", "meitrack", f(31), f(100)},
		{"csq unknown", "meitrack", f(99), nil},
		{"unknown scale", "meitrack", f(64), nil},
	}
	for _, c := range cases {
		got := SignalPercent(c.protocol, c.raw)
		if (got == nil) != (c.want == nil) || (got != nil && *got != *c.want) {
			t.Errorf("%s: got %v, want %v", c.name, deref(got), deref(c.want))
		}
	}
}

func TestBatteryPercentClamps(t *testing.T) {
	v := 104.0
	if got := BatteryPercent(&v); got == nil || *got != 100 {
		t.Fatalf("got %v, want 100", deref(got))
	}
	if BatteryPercent(nil) != nil {
		t.Fatal("absent battery must stay nil")
	}
}

func deref(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}
