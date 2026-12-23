package aisearch

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// 仅剥离常见口语引导与结构助词，避免撕裂专业复合词。
var hanStopPhrases = []string{
	"我想要", "我想找", "帮我找", "给我找", "有没有", "有什么", "找一个", "找一下", "能不能",
	"帮我", "给我", "请问", "想要", "需要", "希望", "能够", "可以", "用来", "用于",
	"如何", "怎么", "什么", "哪些", "那个", "这个", "一个", "一些", "一下",
	"我想", "我要", "我能", "或者", "以及", "还有", "是否",
	"的", "了", "吗", "呢", "啊", "吧", "呀", "嘛", "么",
}

var latinStopWords = map[string]bool{
	"i": true, "me": true, "my": true, "we": true, "you": true,
	"want": true, "need": true, "find": true, "help": true,
	"a": true, "an": true, "the": true, "to": true, "for": true,
	"of": true, "with": true, "that": true, "this": true,
	"can": true, "could": true, "would": true, "able": true,
	"do": true, "make": true, "use": true, "using": true,
	"some": true, "any": true, "is": true, "are": true, "be": true,
	"in": true, "on": true, "about": true, "how": true, "what": true, "which": true,
}

var scopeGenericWords = map[string]struct {
	han   []string
	latin map[string]bool
}{
	"Skills": {han: []string{"技能", "工具"}, latin: map[string]bool{"skill": true, "skills": true}},
	"提示词":    {han: []string{"提示词"}, latin: map[string]bool{"prompt": true, "prompts": true}},
	"备忘录":    {han: []string{"备忘录", "卡片"}, latin: map[string]bool{"memo": true, "memos": true}},
	"MCP":    {han: []string{"服务器"}, latin: map[string]bool{"mcp": true, "server": true, "servers": true}},
}

// 只扩展技能名称和摘要，避免正文里的泛指用语挤占前排。
var skillTerms = []struct {
	han   []string
	match string
}{
	{[]string{"表格", "电子表", "工作簿"}, "spreadsheet* OR xlsx OR excel"},
	{[]string{"代码审查", "代码评审", "代码审核", "审查代码", "审阅代码", "审代码"}, "code AND review*"},
	{[]string{"架构"}, "architectur*"},
	{[]string{"前端", "网页", "界面"}, "frontend OR webdesign OR ui"},
	{[]string{"生成图片", "生成图像", "画图", "绘图", "生图"}, "imagegen OR (image AND generat*)"},
	{[]string{"调试", "排障", "排查", "修复问题"}, "debug* OR diagnos*"},
	{[]string{"翻译"}, "translat*"},
	{[]string{"原型"}, "prototyp*"},
	{[]string{"测试驱动", "单元测试"}, "tdd OR testing"},
	{[]string{"调研", "研究"}, "research*"},
	{[]string{"工单"}, "ticket* OR issue*"},
	{[]string{"交接"}, "handoff"},
	{[]string{"提示词"}, "prompt*"},
	{[]string{"安装技能", "技能安装"}, "skill AND install*"},
	{[]string{"创建技能", "编写技能", "制作技能"}, "skill AND (creat* OR writ*)"},
}

func cleanIntentQuery(q, scope string) string {
	cleaned := q
	for _, phrase := range hanStopPhrases {
		cleaned = strings.ReplaceAll(cleaned, phrase, " ")
	}
	if generic, ok := scopeGenericWords[scope]; ok {
		for _, phrase := range generic.han {
			cleaned = strings.ReplaceAll(cleaned, phrase, " ")
		}
	}
	return cleaned
}

func queryTerms(q, scope string, intentClean bool) []string {
	if intentClean {
		cleaned := buildTerms(tokens(cleanIntentQuery(q, scope)), scope, true)
		if len(cleaned) > 0 {
			return cleaned
		}
	}
	return buildTerms(tokens(q), scope, false)
}

func buildTerms(all []string, scope string, dropStopWords bool) []string {
	var raw []string
	paired := func(i int) bool {
		if i < 0 || i >= len(all) {
			return false
		}
		first, _ := utf8.DecodeRuneInString(all[i])
		return unicode.Is(unicode.Han, first) && utf8.RuneCountInString(all[i]) == 2
	}
	generic := scopeGenericWords[scope]
	hasRichTerm := false
	for i, t := range all {
		first, _ := utf8.DecodeRuneInString(t)
		isHan := unicode.Is(unicode.Han, first)
		if isHan {
			if !paired(i) && (paired(i-1) || paired(i+1)) {
				continue
			}
			if utf8.RuneCountInString(t) >= 2 {
				hasRichTerm = true
			}
		} else {
			if dropStopWords && (latinStopWords[t] || generic.latin[t]) {
				continue
			}
			hasRichTerm = true
		}
		raw = append(raw, t)
	}

	var terms []string
	seen := map[string]bool{}
	for _, t := range raw {
		first, _ := utf8.DecodeRuneInString(t)
		if unicode.Is(unicode.Han, first) {
			if dropStopWords && hasRichTerm && utf8.RuneCountInString(t) == 1 {
				continue
			}
			t = `"` + t + `"`
		} else {
			t = `"` + t + `"*`
		}
		if !seen[t] {
			terms = append(terms, t)
			seen[t] = true
		}
		if len(terms) == 64 {
			break
		}
	}
	return terms
}
