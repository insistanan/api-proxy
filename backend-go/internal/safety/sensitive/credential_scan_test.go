package sensitive

import (
	"github.com/stretchr/testify/require"
	"math/rand"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// 原正则作为 oracle：手写扫描器必须与它的全部结构匹配一致（名称、值区间）。
var highEntropyOraclePattern = regexp.MustCompile(`(?m)(?:^|[\s,{;])["']?([A-Za-z_][A-Za-z0-9_.-]{1,63})["']?\s*[:=]\s*["']?([A-Za-z0-9+/=_-]{24,})`)

func oracleSpans(pattern *regexp.Regexp, text string) []assignmentSpan {
	var spans []assignmentSpan
	for _, index := range pattern.FindAllStringSubmatchIndex(text, -1) {
		if len(index) < 6 || index[2] < 0 || index[4] < 0 {
			continue
		}
		spans = append(spans, assignmentSpan{index[2], index[3], index[4], index[5]})
	}
	return spans
}

func assertSpansMatchOracle(t *testing.T, text string) {
	t.Helper()
	if !hasCaseFoldSpecials(text) {
		// 含 'ſ' / 'K' 的文本在生产中回退到原正则，扫描器不模拟 Unicode 折叠。
		if got, want := scanNamedSecretAssignments(text), oracleSpans(namedSecretPattern, text); !reflect.DeepEqual(got, want) {
			t.Fatalf("named_secret %q:\n手写 %v\n正则 %v", text, got, want)
		}
	}
	if got, want := scanHighEntropyAssignments(text), oracleSpans(highEntropyOraclePattern, text); !reflect.DeepEqual(got, want) {
		t.Fatalf("high_entropy %q:\n手写 %v\n正则 %v", text, got, want)
	}
}

func TestAssignmentScansFixedCases(t *testing.T) {
	long := strings.Repeat("A", 24)
	cases := []string{
		"", "password=secret123", `"password": "hunter2hunter2"`, "PASSWORD = 'abcdef'", "token: abcdef",
		"password=abcde", "password=abcdef", "password=密码密码密码", "password=密码密码密码密码密码密码",
		"api_key=abcdefg", "api-key=abcdefg", "apikey=abcdefg", "api key=abcdefg", "Private_Key = abcdefg", "privatekey=abcdefg",
		"access_key=abcdefg access-token=abcdefg accesstoken=abcdefg", "client_secret=abcdefg clientsecret=abcdefg",
		"aws_secret_access_key=abcdefghij", "AWS_SECRET_ACCESS_KEY=abcdefghij", "credential=abcdefg", "passwd=abcdefg",
		"xpassword=abcdefg", "_password=abcdefg", "my-token=abcdefg", "tokens=abcdefg", "secrets=abcdefg",
		"password\n=abcdefg", "password\r\n=\r\nabcdefg", "password\v=abcdefg", "password =\vabcdefg",
		"\npassword=abcdefg", "\r\npassword=abcdefg", "\rpassword=abcdefg", "a,password=abcdefg", "{password=abcdefg", ";password=abcdefg",
		"password=abc{token=abcdefgh", "password=abcdefg,token=abcdefg", "password=abcdefg\"token=abcdefg",
		`'password'='abcdefg'`, `"password"="abcdefg"`, `"password" : "abc,defg"`, `"password":"ab"`,
		"password==abcdefg", "password=:abcdefg", "password=\"abcdefg\"", "password='abcdefg",
		"token=abcdefg\npassword=abcdefg\nsecret=abcdefg", "x token=abcdefghijklmnop y",
		"api_key_id=abcdefghijklmn", "access_key_id=abcdefghijklmn",
		"name=" + long, "name:" + long, "name: \"" + long + "\"", " name=" + long[:23], "n=" + long, "_x=" + long,
		"a.b-c_d=" + long, strings.Repeat("a", 64) + "=" + long, strings.Repeat("a", 65) + "=" + long,
		"first=" + long + " second=" + long, "first=" + long + ",second=" + long, "first=" + long + "second=" + long,
		"-name=" + long, ".name=" + long, "9name=" + long, "x\n\nname\n\n=\n\n" + long, "\"name\"\t:\t\"" + long + "\"",
		"k==" + long, "k=+/" + long, "k=" + long + "é", "kéy=" + long, "名称name=" + long,
		"token=" + long + "{password=abcdefgh", "ab=" + long + "=" + long,
		"password=abcdefg{\"token\"=abcdefgh", "password=abcdefg{ token=abcdefgh", "password=abcdefg{token=abcdefgh",
		"\"password\"=abcdefg{\"secret\"=abcdefgh", "x=abcdefghij{'token':'abcdefghij'",
	}
	for _, text := range cases {
		assertSpansMatchOracle(t, text)
	}
}

func randomAssignmentText(random *rand.Rand) string {
	pieces := []string{
		"password", "Password", "passwd", "secret", "SECRET", "token", "credential", "private_key", "private-key", "privatekey",
		"api_key", "api-key", "apikey", "access_key", "access-token", "client_secret", "client-secret", "aws_secret_access_key",
		"encryption_key", "signingKey", "name", "x", "_y", "a.b", "my_token",
		"=", ":", " ", "  ", "\t", "\n", "\r\n", "\r", "\v", "\f", "\"", "'", ",", ";", "{", "}", "-", "_", ".", "/", "+", "(",
		"abcdef", "abcdefg", "secret123", AAAA, "AbCdEfGhIjKlMnOpQrStUvWxYz", "密码", "é",
	}
	var builder strings.Builder
	for count := random.Intn(14) + 1; count > 0; count-- {
		builder.WriteString(pieces[random.Intn(len(pieces))])
	}
	return builder.String()
}

const AAAA = "AAAAAAAAAAAAAAAAAAAAAAAAA"

func TestAssignmentScansMatchRegexOnRandomText(t *testing.T) {
	random := rand.New(rand.NewSource(20260102))
	hits := [2]int{}
	iterations := 400000
	if testing.Short() {
		iterations = 40000
	}
	for iteration := 0; iteration < iterations; iteration++ {
		text := randomAssignmentText(random)
		assertSpansMatchOracle(t, text)
		if len(scanNamedSecretAssignments(text)) > 0 {
			hits[0]++
		}
		if len(scanHighEntropyAssignments(text)) > 0 {
			hits[1]++
		}
	}
	if minHits := iterations / 200; hits[0] < minHits || hits[1] < minHits {
		t.Fatalf("随机语料命中太少，差分测试没有意义: named=%d entropy=%d", hits[0], hits[1])
	}
}

func TestAssignmentScansMatchRegexOnRepositoryText(t *testing.T) {
	forEachRepositoryText(t, func(text string) {
		assertSpansMatchOracle(t, text)
	})
}

func TestNamedSecretFallsBackToRegexOnCaseFoldSpecials(t *testing.T) {
	for _, text := range []string{"pa\u017f\u017fword=abcdefgh", "\u212aey=1 token=abcdefgh", "ſecret=abcdefgh"} {
		got := findNamedSecretCandidates(text)
		want := namedSecretCandidatesFromIndices(text, namedSecretPattern.FindAllStringSubmatchIndex(text, -1))
		require.False(t, !reflect.DeepEqual(got, want), "%q: 回退结果 %v 与正则 %v 不一致", text, got, want)
	}
}
