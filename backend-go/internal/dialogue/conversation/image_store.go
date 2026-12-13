package conversation

import (
	"context"
	"fmt"
)

func (r *Registry) LoadConversationImageUnderstanding(ctx context.Context, conversationID string, cacheKey string) (result string, found bool, err error) {
	if r == nil {
		return "", false, nil
	}
	var store *SQLiteStore
	err = r.withRecord(ctx, conversationID, func(rec *Record) error {
		if rec == nil {
			return fmt.Errorf("conversation not found")
		}
		store = r.store
		return nil
	})
	if err != nil || store == nil {
		return "", false, err
	}
	return store.LoadConversationImageUnderstanding(ctx, conversationID, cacheKey)
}

func (r *Registry) SaveConversationImageUnderstanding(ctx context.Context, conversationID string, cacheKey string, result string) error {
	if r == nil {
		return nil
	}
	return r.withRecord(ctx, conversationID, func(rec *Record) error {
		if rec == nil {
			return fmt.Errorf("conversation not found")
		}
		if r.store == nil {
			return nil
		}
		return r.store.UpsertConversationImageUnderstanding(ctx, conversationID, cacheKey, result)
	})
}
