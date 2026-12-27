package handlers

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"inkflow-go/internal/core"
)

// PaperTextureHandler serves the deterministic paper texture overlay used by
// the signing page preview and by server-side signing.
func PaperTextureHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		width, errW := strconv.Atoi(c.Query("w"))
		height, errH := strconv.Atoi(c.Query("h"))
		if errW != nil || errH != nil {
			Error(c, http.StatusBadRequest, 40001, "参数校验失败")
			return
		}
		if err := core.ValidatePaperTextureSize(width, height); err != nil {
			Error(c, http.StatusBadRequest, 40001, "参数校验失败")
			return
		}
		pngBytes, err := core.GetPaperTexturePNG(width, height)
		if err != nil {
			if errors.Is(err, core.ErrInvalidPaperTextureSize) {
				Error(c, http.StatusBadRequest, 40001, "参数校验失败")
				return
			}
			Error(c, http.StatusInternalServerError, 50001, "纹理生成失败")
			return
		}
		c.Header("Cache-Control", "public, max-age=31536000, immutable")
		c.Data(http.StatusOK, "image/png", pngBytes)
	}
}
