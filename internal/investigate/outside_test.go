package investigate

import (
	"strings"
	"testing"
)

func TestHiddenColumnsStayOutOfOutsideAnswers(t *testing.T) {
	hidden := []string{"Truth"}
	got, err := withoutHidden(`{"rows":[{"store":"S1","truth":"planted"}]}`, hidden)
	if err != nil || strings.Contains(got, "planted") || !strings.Contains(got, "S1") {
		t.Errorf("JSON answer %q %v", got, err)
	}
	if got, err := withoutHidden("store,truth\nS1,planted", hidden); err == nil {
		t.Errorf("a CSV answer that names a hidden column was shown: %q", got)
	}
	if got, err := withoutHidden("untruthful but harmless", hidden); err != nil || got != "untruthful but harmless" {
		t.Errorf("plain answer %q %v", got, err)
	}
}
