package memo

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/api/common"
	domain "insistanan/api-proxy/internal/management/memo"
)

func Register(group *gin.RouterGroup, store *domain.Store) {
	routes := group.Group("/memos", common.NoStore, func(c *gin.Context) {
		if store == nil {
			c.AbortWithStatusJSON(503, gin.H{"error": "备忘录不可用，请查看网关运行日志"})
			return
		}
		c.Next()
	})
	routes.GET("", common.JSONQuery(store.List, respondError))
	routes.POST("", save(store, true))
	routes.PUT("/:id", save(store, false))
	routes.DELETE("/:id", func(c *gin.Context) {
		common.WriteJSON(c, 204, nil, store.Delete(c.Request.Context(), c.Param("id"), c.Query("revision")), respondError)
	})
	routes.GET("/:id/attachments/:attachment", func(c *gin.Context) {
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
	})
	routes.POST("/:id/attachments/:attachment/open", func(c *gin.Context) {
		common.WriteJSON(c, 204, nil, store.OpenAttachment(c.Request.Context(), c.Param("id"), c.Param("attachment")), respondError)
	})
}

func save(store *domain.Store, creating bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 256<<20)
		if err := c.Request.ParseMultipartForm(8 << 20); err != nil {
			if c.Request.MultipartForm != nil {
				if cleanupErr := c.Request.MultipartForm.RemoveAll(); cleanupErr != nil {
					log.Printf("[Memo-Upload] 清理上传临时文件失败: %v", cleanupErr)
				}
			}
			c.JSON(400, gin.H{"error": "附件请求无效或总大小超过 256 MiB"})
			return
		}
		if c.Request.MultipartForm == nil {
			c.JSON(400, gin.H{"error": "请使用 multipart/form-data 上传备忘录"})
			return
		}
		defer func() {
			if err := c.Request.MultipartForm.RemoveAll(); err != nil {
				log.Printf("[Memo-Upload] 清理上传临时文件失败: %v", err)
			}
		}()
		var edit domain.Edit
		if err := json.Unmarshal([]byte(c.PostForm("entry")), &edit); err != nil {
			c.JSON(400, gin.H{"error": "备忘录内容格式无效"})
			return
		}
		files := c.Request.MultipartForm.File["files"]
		if len(files) > domain.MaxFiles {
			c.JSON(400, gin.H{"error": "每张卡片最多 20 个附件"})
			return
		}
		uploads := make([]domain.Upload, 0, len(files))
		for _, file := range files {
			if file.Size > domain.MaxFileSize {
				c.JSON(400, gin.H{"error": "单个附件不能超过 100 MiB"})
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
	}
}

func respondError(c *gin.Context, err error) {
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
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	log.Printf("[Memo-API] 备忘录操作失败: %v", err)
	var committed *domain.CommittedError
	c.JSON(500, gin.H{"error": "备忘录操作失败，请查看网关运行日志", "committed": errors.As(err, &committed)})
}
