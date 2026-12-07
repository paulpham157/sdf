package setup

import (
	"encoding/json"
	"testing"
)

func TestMergeIntoComparesJSONValues(t *testing.T) {
	dst := map[string]any{"interval": json.Number("10000"), "hooks": []any{map[string]any{"a": "b"}}}
	src := map[string]any{"interval": 10000, "hooks": []map[string]string{{"a": "b"}}}
	if mergeInto(dst, src) {
		t.Fatal("equal values reported as a change")
	}
	if !mergeInto(dst, map[string]any{"interval": 5000}) || dst["interval"] != 5000 {
		t.Fatal(dst)
	}
	if !mergeInto(dst, map[string]any{"enabled": false}) || dst["enabled"] != false {
		t.Fatal("a new false value was not added")
	}
}
