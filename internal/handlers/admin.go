package handlers

import (
	"database/sql"
	"net/http"

	"github.com/gin-gonic/gin"
)

func StatsHandler(db *sql.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var templateCount, recordCount, fontCount int64
		err := db.QueryRow(`SELECT
			(SELECT COUNT(*) FROM templates WHERE deleted_at IS NULL),
			(SELECT COUNT(*) FROM signing_records WHERE deleted_at IS NULL),
			(SELECT COUNT(*) FROM fonts WHERE deleted_at IS NULL)`).
			Scan(&templateCount, &recordCount, &fontCount)
		if err != nil {
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}
		Success(c, gin.H{
			"template_count": templateCount,
			"record_count":   recordCount,
			"font_count":     fontCount,
		})
	}
}
