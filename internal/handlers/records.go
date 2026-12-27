package handlers

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"inkflow-go/internal/models"
)

func parseRecordImageURLs(raw, imageURL string) []string {
	var urls []string
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &urls); err != nil {
			urls = nil
		}
	}
	filtered := make([]string, 0, len(urls))
	for _, u := range urls {
		if u != "" {
			filtered = append(filtered, u)
		}
	}
	if len(filtered) == 0 && imageURL != "" {
		filtered = append(filtered, imageURL)
	}
	return filtered
}

func ListRecordsHandler(db *sql.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
		templateID := c.Query("template_id")
		start := c.Query("start")
		end := c.Query("end")
		sort := c.DefaultQuery("sort", "time_desc")
		if page < 1 {
			page = 1
		}
		if pageSize < 1 || pageSize > 100 {
			pageSize = 20
		}
		offset := (page - 1) * pageSize

		orderBy := "sr.created_at DESC"
		if sort == "time_asc" {
			orderBy = "sr.created_at ASC"
		}

		var total int64
		countSQL := "SELECT COUNT(*) FROM signing_records WHERE deleted_at IS NULL"
		args := []interface{}{}
		if templateID != "" {
			countSQL += " AND template_id = ?"
			args = append(args, templateID)
		}
		if start != "" {
			countSQL += " AND created_at >= ?"
			args = append(args, start)
		}
		if end != "" {
			countSQL += " AND created_at <= ?"
			args = append(args, end)
		}
		if err := db.QueryRow(countSQL, args...).Scan(&total); err != nil {
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}

		dataSQL := `SELECT sr.id, sr.template_id, COALESCE(t.name,''), COALESCE(sr.fields_data,'{}'), COALESCE(sr.image_url,''), COALESCE(sr.image_urls,'[]'), COALESCE(sr.ip_address,''), sr.created_at 
			FROM signing_records sr LEFT JOIN templates t ON sr.template_id = t.id WHERE sr.deleted_at IS NULL`
		if templateID != "" {
			dataSQL += " AND sr.template_id = ?"
		}
		if start != "" {
			dataSQL += " AND sr.created_at >= ?"
		}
		if end != "" {
			dataSQL += " AND sr.created_at <= ?"
		}
		dataSQL += " ORDER BY " + orderBy + " LIMIT ? OFFSET ?"
		queryArgs := make([]interface{}, len(args))
		copy(queryArgs, args)
		queryArgs = append(queryArgs, pageSize, offset)

		rows, err := db.Query(dataSQL, queryArgs...)
		if err != nil {
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}
		defer rows.Close()

		items := []models.SigningRecord{}
		for rows.Next() {
			var item models.SigningRecord
			var imageURLsRaw string
			if err := rows.Scan(&item.ID, &item.TemplateID, &item.TemplateName, &item.FieldsData, &item.ImageURL, &imageURLsRaw, &item.IP, &item.CreatedAt); err != nil {
				Error(c, http.StatusInternalServerError, 50001, "数据库错误")
				return
			}
			item.ImageURLs = parseRecordImageURLs(imageURLsRaw, item.ImageURL)
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}
		Page(c, items, total, page, pageSize)
	}
}

func GetRecordHandler(db *sql.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil {
			Error(c, http.StatusBadRequest, 40001, "参数校验失败")
			return
		}
		var item models.SigningRecord
		var imageURLsRaw string
		err = db.QueryRow(`SELECT sr.id, sr.template_id, COALESCE(t.name,''), COALESCE(sr.fields_data,'{}'), COALESCE(sr.image_url,''), COALESCE(sr.image_urls,'[]'), COALESCE(sr.ip_address,''), sr.created_at 
			FROM signing_records sr LEFT JOIN templates t ON sr.template_id = t.id WHERE sr.id = ? AND sr.deleted_at IS NULL`, id).
			Scan(&item.ID, &item.TemplateID, &item.TemplateName, &item.FieldsData, &item.ImageURL, &imageURLsRaw, &item.IP, &item.CreatedAt)
		if err == sql.ErrNoRows {
			Error(c, http.StatusNotFound, 40003, "资源不存在")
			return
		}
		if err != nil {
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}
		item.ImageURLs = parseRecordImageURLs(imageURLsRaw, item.ImageURL)
		Success(c, item)
	}
}

func DeleteRecordHandler(db *sql.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil {
			Error(c, http.StatusBadRequest, 40001, "参数校验失败")
			return
		}
		result, err := db.Exec("UPDATE signing_records SET deleted_at = CURRENT_TIMESTAMP WHERE id = ? AND deleted_at IS NULL", id)
		if err != nil {
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}
		if rows, _ := result.RowsAffected(); rows == 0 {
			Error(c, http.StatusNotFound, 40003, "资源不存在")
			return
		}
		Success(c, nil)
	}
}
