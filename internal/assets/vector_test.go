package assets

import (
	"bytes"
	"strings"
	"testing"
)

func TestVectorGrammarRejectsRawMarkupAndInvalidGeometry(t *testing.T) {
	spec := GenerationConstraints{Width: 100, Height: 50, AnchorNames: []string{"door"}}
	valid := `{"groups":[{"name":"door","shapes":[{"kind":"rect","color":"#123456","values":[10,5,30,40]}]}]}`
	for _, body := range []string{
		strings.Replace(valid, `"#123456"`, `"url(https://example.org)"`, 1),
		strings.Replace(valid, `"#123456"`, `"\"><script>alert(1)</script>"`, 1),
		strings.Replace(valid, `"door"`, `"other"`, 1),
		strings.Replace(valid, `[10,5,30,40]`, `[10,5,0,40]`, 1),
		strings.Replace(valid, `[10,5,30,40]`, `[10,5,30,60]`, 1),
		strings.Replace(valid, `[10,5,30,40]`, `[10,5,null,40]`, 1),
		strings.Replace(valid, `[10,5,30,40]`, `[10,5,1e999,40]`, 1),
		strings.Replace(valid, `"kind":"rect"`, `"kind":"image","href":"local.svg"`, 1),
		strings.Replace(valid, `"kind":"rect"`, `"kind":"rect","kind":"rect"`, 1),
		valid + `{}`,
	} {
		draw, err := DecodeVector([]byte(body))
		if err == nil {
			if _, _, err = CompileVector(spec, draw); err == nil {
				t.Fatalf("accepted invalid drawing %s", body)
			}
		}
	}
	draw, err := DecodeVector([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	a, anchors, err := CompileVector(spec, draw)
	if err != nil || len(anchors) != 1 || anchors["door"].X != .1 || !strings.Contains(string(a), `<rect x="10"`) {
		t.Fatalf("valid drawing failed: %s %+v %v", a, anchors, err)
	}
	b, _, err := CompileVector(spec, draw)
	if err != nil || !bytes.Equal(a, b) {
		t.Fatal("vector compilation was not deterministic")
	}
}
