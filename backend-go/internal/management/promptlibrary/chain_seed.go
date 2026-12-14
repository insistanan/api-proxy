package promptlibrary

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

func seedChainTemplates(ctx context.Context, db *sql.DB) error {
	return sqlitedb.WithWriteTx(ctx, db, "PromptLibrary", func(tx *sql.Tx) error {
		// 标记和模板同事务写入。即使用户删光模板，下次打开也不再补回。
		result, err := tx.ExecContext(ctx, `INSERT INTO prompt_library_seeds (name) VALUES ('chain-examples-v1') ON CONFLICT(name) DO NOTHING`)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil || count == 0 {
			return err
		}
		for _, input := range initialChainTemplates() {
			if err := input.validate(false); err != nil {
				return fmt.Errorf("初始化提示词链模板 %s: %w", input.Name, err)
			}
			graph, err := json.Marshal(input)
			if err != nil {
				return err
			}
			if _, err := insertChain(ctx, tx, input, graph); err != nil {
				return fmt.Errorf("写入提示词链模板 %s: %w", input.Name, err)
			}
		}
		return nil
	})
}

func initialChainTemplates() []ChainInput {
	return []ChainInput{
		{
			Name: "把想法变成产品方案", IsTemplate: true,
			Nodes: []ChainNode{
				{
					ID: "terms", Title: "这个该怎么说？", Width: 328, Height: 216,
					Content: "我想做一个 xxx，大概想实现 xxx 这样的效果，但不知道专业上怎么说。帮我找几个贴切的词，用大白话讲讲它们的区别，再帮我把这个想法说清楚。",
				},
				{
					ID: "research", Title: "别人是怎么做的？", Y: 264, Width: 328, Height: 216,
					Content: "我想做的产品是 xxx，主要给 xxx 用。帮我上网找几个解决类似问题的产品，看看它们具体怎么做，哪些地方值得借鉴，哪些坑可以避开。把参考链接也附上。",
				},
				{
					ID: "design", Title: "帮我设计一个方案", X: 420, Y: 132, Width: 328, Height: 216,
					Content: "结合我想做的产品、刚整理好的专业词汇和调研资料，帮我设计一个方案。从用户第一次打开产品讲起，走一遍最常用的流程。第一版先做什么、哪些可以以后再做？说说你的理由。",
				},
				{
					ID: "tasks", Title: "写成文档，拆成待办", X: 840, Y: 132, Width: 344, Height: 216,
					Content: "把刚才的方案写到 docs/设计方案和todo/ 目录下。设计方案.md 写详细方案，todo.md 按顺序列出要做的事，每项用 - [ ] 开头。以后每做完一项，就把对应的框勾上，改成 - [x]。",
				},
			},
			Edges: []ChainEdge{{"terms", "design"}, {"research", "design"}, {"design", "tasks"}},
		},
		{
			Name: "我真的说清楚了吗？", IsTemplate: true,
			Nodes: []ChainNode{
				{
					ID: "merchant", Title: "商家怎么算？", Width: 352, Height: 216,
					Content: "我店里准备做活动，先用优惠券，再看剩下的金额够不够 200 元，够了就再减 30 元。顾客买了 220 元的东西，用一张 30 元的券，最后我该收多少钱？帮我算一下，写出过程。",
				},
				{
					ID: "customer", Title: "顾客以为要付多少？", Y: 264, Width: 352, Height: 216,
					Content: "你去买东西，看到广告写着「全场满 200 减 30，优惠券可叠加使用！」你挑了 220 元的商品，手里还有一张 30 元的优惠券。只看这句广告，你觉得结账时要付多少钱？你是怎么算的？",
				},
				{
					ID: "compare", Title: "这句广告怎么改？", X: 464, Y: 132, Width: 352, Height: 216,
					Content: "把商家和顾客的两份算法放在一起看看。双方理解的优惠顺序一样吗？广告里哪几个字容易让人误会？按商家实际的优惠规则，帮我改成一句简短、好懂的广告，让顾客看完就能算对到手价。",
				},
			},
			Edges: []ChainEdge{{"merchant", "compare"}, {"customer", "compare"}},
		},
	}
}
