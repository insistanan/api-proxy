package memo

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"

	"insistanan/api-proxy/internal/api/common"
	domain "insistanan/api-proxy/internal/management/memo"
)

func Register(group common.Router, store *domain.Store) {
	routes := group.With(common.NoStoreMiddleware, common.RequireService(store != nil, "备忘录不可用，请查看网关运行日志"))
	routes.Get("/memos", common.JSONQuery(store.List, respondError))
	routes.Post("/memos", save(store, true))
	routes.Put("/memos/{id}", save(store, false))
	routes.Delete("/memos/{id}", common.Handle(func(c *common.Context) {
		common.WriteJSON(c, 204, nil, store.Delete(c.Request.Context(), c.Param("id"), c.Query("revision")), respondError)
	}))
	routes.Get("/memos/{id}/attachments/{attachment}", common.Handle(func(c *common.Context) {
		file, attachment, err := store.Attachment(c.Request.Context(), c.Param("id"), c.Param("attachment"))
		if err != nil {
			respondError(c, err)
			return
		}
		defer file.Close()
		stat, err := file.Stat()
		if err != nil {
			respondError(c, err)
			return
		}
		disposition := "attachment"
		if c.Query("preview") == "true" && len(attachment.MediaType) >= 6 && attachment.MediaType[:6] == "image/" {
			disposition = "inline"
		}
		c.Header("Content-Type", attachment.MediaType)
		c.Header("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": attachment.Name}))
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Content-Security-Policy", "sandbox; default-src 'none'")
		http.ServeContent(c.Writer, c.Request, attachment.Name, stat.ModTime(), file)
	}))
	routes.Post("/memos/{id}/attachments/{attachment}/open", common.Handle(func(c *common.Context) {
		common.WriteJSON(c, 204, nil, store.OpenAttachment(c.Request.Context(), c.Param("id"), c.Param("attachment")), respondError)
	}))
}

func save(store *domain.Store, creating bool) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 256<<20)
		if err := c.Request.ParseMultipartForm(8 << 20); err != nil {
			if c.Request.MultipartForm != nil {
				if cleanupErr := c.Request.MultipartForm.RemoveAll(); cleanupErr != nil {
					log.Printf("[Memo-Upload] 清理上传临时文件失败: %v", cleanupErr)
				}
			}
			c.JSON(400, map[string]any{"error": "附件请求无效或总大小超过 256 MiB"})
			return
		}
		if c.Request.MultipartForm == nil {
			c.JSON(400, map[string]any{"error": "请使用 multipart/form-data 上传备忘录"})
			return
		}
		defer func() {
			if err := c.Request.MultipartForm.RemoveAll(); err != nil {
				log.Printf("[Memo-Upload] 清理上传临时文件失败: %v", err)
			}
		}()
		var edit domain.Edit
		if err := json.Unmarshal([]byte(c.Request.PostFormValue("entry")), &edit); err != nil {
			c.JSON(400, map[string]any{"error": "备忘录内容格式无效"})
			return
		}
		files := c.Request.MultipartForm.File["files"]
		if len(files) > domain.MaxFiles {
			c.JSON(400, map[string]any{"error": "每张卡片最多 20 个附件"})
			return
		}
		uploads := make([]domain.Upload, 0, len(files))
		for _, file := range files {
			if file.Size > domain.MaxFileSize {
				c.JSON(400, map[string]any{"error": "单个附件不能超过 100 MiB"})
				return
			}
			uploads = append(uploads, domain.Upload{Name: file.Filename, Open: func() (io.ReadCloser, error) { return file.Open() }})
		}
		id, status := c.Param("id"), 200
		if creating {
			id, status = "", 201
		}
		entry, err := store.Save(c.Request.Context(), id, edit, uploads)
		common.WriteJSON(c, status, entry, err, respondError)
	})
}

func respondError(c *common.Context, err error) {
	status := 500
	switch {
	case errors.Is(err, domain.ErrInvalid):
		status = 400
	case errors.Is(err, domain.ErrNotFound):
		status = 404
	case errors.Is(err, domain.ErrConflict):
		status = 409
	}
	if status != 500 {
		c.JSON(status, map[string]any{"error": err.Error()})
		return
	}
	log.Printf("[Memo-API] 备忘录操作失败: %v", err)
	var committed *domain.CommittedError
	c.JSON(500, map[string]any{"error": "备忘录操作失败，请查看网关运行日志", "committed": errors.As(err, &committed)})
}
