package render

import "testing"

// The noise tiles, has mip levels that keep its mean, and fills its range:
// the shapes of clouds are tuned to that.
func TestCloudNoise(t *testing.T) {
	n := makeCloudNoise()
	var count [4][256]int
	for _, layer := range n {
		for i, v := range layer[0] {
			count[i%4][v]++
		}
	}
	total := cloudNoiseSize * cloudNoiseSize * cloudNoiseLayers
	for c := range count {
		var at [3]int
		sum := 0
		for v, k := range count[c] {
			sum += k
			for i, share := range [3]int{5, 50, 95} {
				if at[i] == 0 && sum*100 >= total*share {
					at[i] = v
				}
			}
		}
		// The shader takes 0.5 for the bottom of red and 0.93 for its top.
		want := [3]int{74, 122, 173}
		if c == 0 {
			want = [3]int{134, 192, 234}
		}
		for i := range at {
			if at[i] < want[i]-8 || at[i] > want[i]+8 {
				t.Errorf("channel %d: %v, want %v", c, at, want)
				break
			}
		}
	}
	// Steps over the edges are no larger than those inside.
	const size = cloudNoiseSize
	step := func(x0, x1 int) (sum int) {
		for i := range size {
			for _, layer := range []int{0, 40, 90} {
				a, b := n[layer][0][4*(i*size+x0)], n[layer][0][4*(i*size+x1)]
				sum += max(int(a)-int(b), int(b)-int(a))
			}
		}
		return sum
	}
	if edge, inside := step(size-1, 0), step(30, 31)+step(77, 78); edge > inside {
		t.Errorf("a seam of %d, inside %d", edge, inside/2)
	}
	var mean [2]int
	for i, m := range []int{0, 5} {
		for _, v := range n[7][m] {
			mean[i] += int(v)
		}
		mean[i] /= len(n[7][m])
	}
	if d := mean[0] - mean[1]; d < -2 || d > 2 {
		t.Errorf("mip levels change the mean: %v", mean)
	}
}
