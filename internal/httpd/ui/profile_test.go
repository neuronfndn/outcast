package ui

import (
	"slices"
	"testing"
)

func TestHeights(t *testing.T) {
	for _, v := range [][]int64{{0, 0, 0}, {1, 1, 1}, {0, 85, 0}, {0, 0, 7}, {900, 899, 1}, {3, 2, 1}, {0, 5000, 4999}, {0, 0, 0, 0}, {1, 2, 3, 900}, {900, 899, 898, 897}, {0, 34, 0, 0}} {
		y := heights(v, max(1, slices.Max(v)))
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
