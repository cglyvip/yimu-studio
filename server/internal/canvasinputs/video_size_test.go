package canvasinputs

import "testing"

func TestBuildVideoInputsPreservesExplicitSize(t *testing.T) {
	for _, size := range []string{"720P", "1080P", "2K"} {
		t.Run(size, func(t *testing.T) {
			got := BuildVideoInputs("镜头推进", "", map[string]any{"size": size, "resolution": "480P"}, nil, nil, nil)
			if got["size"] != size {
				t.Fatalf("用户 size 被派生尺寸覆盖：got=%v want=%s", got["size"], size)
			}
		})
	}
}
