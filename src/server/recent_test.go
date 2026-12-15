package server

import "testing"

func TestRecentPageLinks(t *testing.T) {
	tests := []struct {
		name       string
		current    int
		pages      int
		wantNumber []int
		wantGaps   int
	}{
		{name: "single page", current: 1, pages: 1, wantNumber: []int{1}},
		{name: "short range", current: 3, pages: 5, wantNumber: []int{1, 2, 3, 4, 5}},
		{name: "middle window", current: 10, pages: 20, wantNumber: []int{1, 8, 9, 10, 11, 12, 20}, wantGaps: 2},
		{name: "start window", current: 1, pages: 20, wantNumber: []int{1, 2, 3, 4, 5, 6, 20}, wantGaps: 1},
		{name: "end window", current: 20, pages: 20, wantNumber: []int{1, 15, 16, 17, 18, 19, 20}, wantGaps: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			links := recentPageLinks(test.current, test.pages)
			var numbers []int
			gaps := 0
			currentFound := false
			for _, link := range links {
				if link.Ellipsis {
					gaps++
					continue
				}
				numbers = append(numbers, link.Number)
				if link.Number == test.current {
					currentFound = link.Current
				}
			}
			if len(numbers) > 7 {
				t.Errorf("page number links = %v, want at most 7", numbers)
			}
			if len(numbers) != len(test.wantNumber) {
				t.Fatalf("page number links = %v, want %v", numbers, test.wantNumber)
			}
			for index, number := range numbers {
				if number != test.wantNumber[index] {
					t.Errorf("page number links = %v, want %v", numbers, test.wantNumber)
					break
				}
			}
			if gaps != test.wantGaps {
				t.Errorf("page gaps = %d, want %d", gaps, test.wantGaps)
			}
			if !currentFound {
				t.Errorf("current page %d is not marked current", test.current)
			}
		})
	}
}
