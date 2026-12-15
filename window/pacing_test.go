package window

import "testing"

func TestMaxFPSAtRunTime(t *testing.T) {
	p := New(Config{MaxFPS: 30})
	if p.MaxFPS() != 30 {
		t.Fatal(p.MaxFPS())
	}
	for in, want := range map[int]int{60: 60, 0: 0, -5: 0, 1 << 40: 1000} {
		if p.SetMaxFPS(in); p.MaxFPS() != want {
			t.Errorf("SetMaxFPS(%d) gives %d, want %d", in, p.MaxFPS(), want)
		}
	}
}
