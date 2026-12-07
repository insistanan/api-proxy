package history

import "context"

// Snapshot 是与阅读器相同修订的完整消息；调用者可修改返回值，不影响阅读器缓存。
// Revision 相同时不重新解析正文。图片仍只由原生阅读器展示，后台分析只获得占位标记。
type Snapshot struct {
	Session  Session
	Revision string
	Messages []Message
	Notices  []string
}

func (s *Service) ReadSnapshot(ctx context.Context, id, previous string) (Snapshot, error) {
	loaded, err := s.loadRevision(ctx, id, previous, true)
	if err != nil {
		return Snapshot{}, err
	}
	if loaded == nil {
		return Snapshot{Revision: previous}, nil
	}
	result := Snapshot{Session: loaded.session, Revision: loaded.revision, Notices: append([]string{}, loaded.notices...)}
	for _, original := range loaded.messages {
		message := original
		message.Blocks = append([]Block{}, original.Blocks...)
		message.Usage = nil
		for i := range message.Blocks {
			if message.Blocks[i].Kind == "image" {
				message.Blocks[i].Text = "[图片内容未提供给分析模型]"
			}
		}
		result.Messages = append(result.Messages, message)
	}
	return result, nil
}
