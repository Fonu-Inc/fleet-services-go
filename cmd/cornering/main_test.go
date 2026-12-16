package main

import "testing"

func TestPartitionIndex(t *testing.T) {
	cases := []struct {
		explicit, pod string
		want          int
		ok            bool
	}{
		{"", "tracking-cornering-3", 3, true},
		{"2", "tracking-cornering-3", 2, true},
		{"", "", 0, true},
		{"", "tracking-cornering-7f9c-abcde", 0, false},
	}
	for _, c := range cases {
		got, err := partitionIndex(c.explicit, c.pod)
		if (err == nil) != c.ok || (c.ok && got != c.want) {
			t.Fatalf("partitionIndex(%q, %q) = %d, %v", c.explicit, c.pod, got, err)
		}
	}
}
