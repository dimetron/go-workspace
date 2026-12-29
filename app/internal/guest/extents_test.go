package guest

import "testing"

func TestExtents(t *testing.T) {
	a := Union(Extents{{10, 20}, {0, 5}}, Extents{{15, 30}, {30, 40}, {90, 95}})
	if len(a) != 3 || a[1] != (extent{10, 40}) {
		t.Fatalf("%v", a)
	}
	for _, c := range []struct {
		other Extents
		want  int64
	}{
		{nil, 40},
		{a, 0},
		{Extents{{0, 100}}, 0},
		{Extents{{12, 14}, {18, 92}}, 5 + 2 + 4 + 3}, // 0-5, 10-12, 14-18 and 92-95
		{Extents{{3, 11}}, 37},
	} {
		if got := a.Outside(c.other); got != c.want {
			t.Errorf("outside of %v: %d, want %d", c.other, got, c.want)
		}
	}
}
