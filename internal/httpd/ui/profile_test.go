package ui

import "testing"

func TestHeights(t *testing.T) {
	for _, v := range [][3]int64{{0, 0, 0}, {1, 1, 1}, {0, 85, 0}, {0, 0, 7}, {900, 899, 1}, {3, 2, 1}, {0, 5000, 4999}} {
		y := heights(v, max(1, v[0], v[1], v[2]))
		for i := range y {
			if y[i] < chartTop || y[i] > chartBottom {
				t.Errorf("%v: %v leaves the chart", v, y)
			}
			for j := range y {
				if i != j && max(y[i]-y[j], y[j]-y[i]) < chartGap {
					t.Errorf("%v: %v overlaps", v, y)
				}
				if v[i] > v[j] && y[i] > y[j] {
					t.Errorf("%v: %v puts more below less", v, y)
				}
			}
		}
	}
}
