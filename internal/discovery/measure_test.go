package discovery

import "testing"

func TestPickMeasure(t *testing.T) {
	rows := []Record{{ID: "a", Fields: map[string]any{"id": 1.0, "ticket_count": 4.0, "unitPrice": 2.0, "staff": 3.0, "site": "A"}}}
	for question, want := range map[string]string{
		"Why are tickets rising?":        "ticket_count",
		"what drives the unit price":     "unitPrice",
		"why is staff low":               "staff",
		"what is going on here?":         "",
		"compare staff with unit prices": "unitPrice",
	} {
		for i := 0; i < 50; i++ {
			got, options := PickMeasure(question, rows, nil)
			if got != want || len(options) != 3 {
				t.Fatalf("%q picked %q from %v, want %q", question, got, options, want)
			}
		}
	}
	if got, _ := PickMeasure("anything", []Record{{Fields: map[string]any{"cost": 2.0, "site": "A"}}}, nil); got != "cost" {
		t.Fatalf("a single numeric column should be used, got %q", got)
	}
	tie := []Record{{Fields: map[string]any{"open_tickets": 1.0, "closed_tickets": 1.0}}}
	if got, options := PickMeasure("why so many tickets", tie, nil); got != "" || len(options) != 2 {
		t.Fatalf("a tie must not be guessed: %q %v", got, options)
	}
	if got, options := PickMeasure("cost", []Record{{Fields: map[string]any{"cost": 2.0}}}, []string{"cost"}); got != "" || len(options) != 0 {
		t.Fatalf("excluded column was picked: %q %v", got, options)
	}
}
