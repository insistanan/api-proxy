package sensitive

import (
	"math/rand"
	"reflect"
	"regexp"
	"testing"
)

// 旧实现作为 oracle：手写扫描器必须与它逐位置一致。
var ipv4OraclePattern = regexp.MustCompile(`\b(?:[0-9]{1,3}\.){3}[0-9]{1,3}\b`)

func ipv4Oracle(text string) [][2]int {
	var spans [][2]int
	for _, index := range ipv4OraclePattern.FindAllStringIndex(text, -1) {
		spans = append(spans, [2]int{index[0], index[1]})
	}
	return spans
}

func TestFindIPv4SpansFixedCases(t *testing.T) {
	cases := []string{
		"", "1.2.3.4", " 1.2.3.4 ", "8.8.8.8:53", "ip=203.0.113.9.", "1.2.3.4.5", "1.2.3.4.5.6.7.8",
		"a1.2.3.4", "_1.2.3.4", "1.2.3.4a", "1.2.3.4_", "1.2.3.45a", "1.2.3.456", "1.2.3.4567",
		"1234.1.1.1", "1.1234.1.1", "0.0.0.0", "999.999.999.999", "01.02.03.04", "v1.2.3.4", "版本1.2.3.4结束",
		"1.2.3", "1..2.3.4", "1.2.3.", "-1.2.3.4-", "(10.0.0.1)", "[8.8.4.4]", "10.0.0.1\n10.0.0.2",
		"9.1.2.3.4", "1.2.3.4\u00e9", "\u00e91.2.3.4", "12.34.56.78.90.12.34.56",
	}
	for _, text := range cases {
		if got, want := findIPv4Spans(text), ipv4Oracle(text); !reflect.DeepEqual(got, want) {
			t.Fatalf("%q: 手写扫描 %v 与正则 %v 不一致", text, got, want)
		}
	}
}

func TestFindIPv4SpansMatchesRegexOnRandomText(t *testing.T) {
	random := rand.New(rand.NewSource(4))
	alphabet := []string{"0", "1", "9", "2", "5", ".", ".", ".", "a", "_", "-", " ", ":", "\n", "é", "v", "12", "255", "999", "1234"}
	for iteration := 0; iteration < 400000; iteration++ {
		length := random.Intn(30) + 1
		text := ""
		for range length {
			text += alphabet[random.Intn(len(alphabet))]
		}
		if got, want := findIPv4Spans(text), ipv4Oracle(text); !reflect.DeepEqual(got, want) {
			t.Fatalf("%q: 手写扫描 %v 与正则 %v 不一致", text, got, want)
		}
	}
}
