package handlers

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"inkflow-go/internal/core"
	"inkflow-go/internal/models"
)

func ListTemplatesHandler(db *sql.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
		keyword := c.Query("keyword")
		if page < 1 {
			page = 1
		}
		if pageSize < 1 || pageSize > 100 {
			pageSize = 20
		}
		offset := (page - 1) * pageSize

		var total int64
		countSQL := "SELECT COUNT(*) FROM templates WHERE deleted_at IS NULL"
		args := []interface{}{}
		if keyword != "" {
			countSQL += " AND name LIKE ?"
			args = append(args, "%"+keyword+"%")
		}
		if err := db.QueryRow(countSQL, args...).Scan(&total); err != nil {
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}

		dataSQL := `SELECT t.id, t.name, COALESCE(t.bg_image,''),
			COALESCE(NULLIF((SELECT COUNT(*) FROM template_pages p WHERE p.template_id = t.id), 0), 1),
			t.created_at
			FROM templates t WHERE t.deleted_at IS NULL`
		if keyword != "" {
			dataSQL += " AND t.name LIKE ?"
		}
		dataSQL += " ORDER BY t.created_at DESC LIMIT ? OFFSET ?"
		queryArgs := make([]interface{}, len(args))
		copy(queryArgs, args)
		queryArgs = append(queryArgs, pageSize, offset)

		rows, err := db.Query(dataSQL, queryArgs...)
		if err != nil {
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}
		defer rows.Close()

		items := []models.TemplateListItem{}
		for rows.Next() {
			var item models.TemplateListItem
			if err := rows.Scan(&item.ID, &item.Name, &item.BgImage, &item.PageCount, &item.CreatedAt); err != nil {
				Error(c, http.StatusInternalServerError, 50001, "数据库错误")
				return
			}
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}
		Page(c, items, total, page, pageSize)
	}
}

func CreateTemplateHandler(db *sql.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Name        string                    `json:"name"`
			Handwriting *models.HandwritingConfig `json:"handwriting"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			Error(c, http.StatusBadRequest, 40001, "参数校验失败")
			return
		}
		if req.Name == "" {
			req.Name = "未命名模板"
		}
		tx, err := db.Begin()
		if err != nil {
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}
		defer tx.Rollback()

		result, err := tx.Exec("INSERT INTO templates (name) VALUES (?)", req.Name)
		if err != nil {
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}
		id, _ := result.LastInsertId()
		if _, err := tx.Exec(`INSERT INTO template_pages (template_id, page_index, name, bg_image, width, height)
			VALUES (?, 0, '第 1 页', '', 800, 1000)`, id); err != nil {
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}

		hw := models.DefaultHandwriting()
		if req.Handwriting != nil {
			hw = hw.Merge(*req.Handwriting)
		}
		if _, err := tx.Exec(`INSERT INTO template_handwriting
			(template_id, font_family, paper_enabled, paper_opacity, fiber_count, dot_count,
			 global_tilt, baseline_drift, char_jitter, char_rotation,
			 ink_opacity_min, ink_opacity_max, char_spacing,
			 ink_spots_enabled, ink_spots_chance, ink_spots_max,
			 shadow_blur, checkbox_enabled)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, hw.FontFamily,
			boolToInt(hw.PaperEnabled), hw.PaperOpacity, hw.FiberCount, hw.DotCount,
			hw.GlobalTilt, hw.BaselineDrift, hw.CharJitter, hw.CharRotation,
			hw.InkOpacityMin, hw.InkOpacityMax, hw.CharSpacing,
			boolToInt(hw.InkSpotsEnabled), hw.InkSpotsChance, hw.InkSpotsMax,
			hw.ShadowBlur, boolToInt(hw.CheckboxEnabled)); err != nil {
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}

		if err := tx.Commit(); err != nil {
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}
		Success(c, gin.H{"id": id})
	}
}

func GetTemplateHandler(db *sql.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil {
			Error(c, http.StatusBadRequest, 40001, "参数校验失败")
			return
		}
		var t models.Template
		err = db.QueryRow("SELECT id, name, COALESCE(bg_image,''), width, height, created_at FROM templates WHERE id = ? AND deleted_at IS NULL", id).
			Scan(&t.ID, &t.Name, &t.BgImage, &t.Width, &t.Height, &t.CreatedAt)
		if err == sql.ErrNoRows {
			Error(c, http.StatusNotFound, 40003, "资源不存在")
			return
		}
		if err != nil {
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}

		result := models.TemplateWithHandwriting{Template: t}

		pages, err := queryPages(db, id)
		if err != nil {
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}
		if len(pages) == 0 {
			page, err := ensureDefaultPage(db, id)
			if err != nil {
				Error(c, http.StatusInternalServerError, 50001, "数据库错误")
				return
			}
			pages = []models.TemplatePage{page}
		}
		result.Pages = pages

		result.Controls = queryControls(db, id)
		for i := range result.Controls {
			if result.Controls[i].PageID == 0 {
				result.Controls[i].PageID = pages[0].ID
			}
		}
		if result.Controls == nil {
			result.Controls = []models.Control{}
		}

		result.Rules = queryRules(db, id)

		result.Handwriting = queryHandwriting(db, id)

		Success(c, result)
	}
}

func UpdateTemplateHandler(db *sql.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil {
			Error(c, http.StatusBadRequest, 40001, "参数校验失败")
			return
		}
		var req struct {
			Name        *string                   `json:"name"`
			BgImage     *string                   `json:"bg_image"`
			Width       *int                      `json:"width"`
			Height      *int                      `json:"height"`
			Controls    *[]models.ControlRow      `json:"controls"`
			Rules       *[]models.RuleRow         `json:"rules"`
			Pages       *[]models.TemplatePage    `json:"pages"`
			Handwriting *models.HandwritingConfig `json:"handwriting"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			Error(c, http.StatusBadRequest, 40001, "参数校验失败")
			return
		}

		tx, err := db.Begin()
		if err != nil {
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}
		defer tx.Rollback()

		setClauses := []string{}
		args := []interface{}{}
		if req.Name != nil {
			setClauses = append(setClauses, "name=?")
			args = append(args, *req.Name)
		}
		if req.BgImage != nil {
			setClauses = append(setClauses, "bg_image=?")
			args = append(args, *req.BgImage)
		}
		if req.Width != nil {
			setClauses = append(setClauses, "width=?")
			args = append(args, *req.Width)
		}
		if req.Height != nil {
			setClauses = append(setClauses, "height=?")
			args = append(args, *req.Height)
		}
		if len(setClauses) > 0 {
			sqlStr := "UPDATE templates SET " + strings.Join(setClauses, ", ") + " WHERE id=? AND deleted_at IS NULL"
			args = append(args, id)
			if _, err := tx.Exec(sqlStr, args...); err != nil {
				Error(c, http.StatusInternalServerError, 50001, "数据库错误")
				return
			}
		}

		pageIDMap := map[int64]int64{}
		var defaultPageID int64
		if req.Pages != nil {
			incoming := *req.Pages
			if len(incoming) == 0 {
				Error(c, http.StatusBadRequest, 40001, "至少保留一页")
				return
			}
			existingPages, err := queryPages(tx, id)
			if err != nil {
				Error(c, http.StatusInternalServerError, 50001, "数据库错误")
				return
			}
			existingSet := map[int64]bool{}
			for _, p := range existingPages {
				existingSet[p.ID] = true
			}
			kept := map[int64]bool{}
			for i, page := range incoming {
				name := page.Name
				if name == "" {
					name = fmt.Sprintf("第 %d 页", i+1)
				}
				w, h := page.Width, page.Height
				if w <= 0 {
					w = 800
				}
				if h <= 0 {
					h = 1000
				}
				var actualID int64
				if page.ID > 0 && existingSet[page.ID] {
					actualID = page.ID
					if _, err := tx.Exec(`UPDATE template_pages SET page_index=?, name=?, bg_image=?, width=?, height=? WHERE id=? AND template_id=?`,
						i, name, page.BgImage, w, h, actualID, id); err != nil {
						Error(c, http.StatusInternalServerError, 50001, "数据库错误")
						return
					}
				} else {
					res, err := tx.Exec(`INSERT INTO template_pages (template_id, page_index, name, bg_image, width, height) VALUES (?, ?, ?, ?, ?, ?)`,
						id, i, name, page.BgImage, w, h)
					if err != nil {
						Error(c, http.StatusInternalServerError, 50001, "数据库错误")
						return
					}
					actualID, _ = res.LastInsertId()
				}
				kept[actualID] = true
				pageIDMap[actualID] = actualID
				if page.ID != 0 {
					pageIDMap[page.ID] = actualID
				}
				if i == 0 {
					defaultPageID = actualID
				}
			}
			for oldID := range existingSet {
				if kept[oldID] {
					continue
				}
				if _, err := tx.Exec(`DELETE FROM template_pages WHERE id=? AND template_id=?`, oldID, id); err != nil {
					Error(c, http.StatusInternalServerError, 50001, "数据库错误")
					return
				}
			}
			first := incoming[0]
			firstW, firstH := first.Width, first.Height
			if firstW <= 0 {
				firstW = 800
			}
			if firstH <= 0 {
				firstH = 1000
			}
			if _, err := tx.Exec(`UPDATE templates SET bg_image=?, width=?, height=? WHERE id=?`, first.BgImage, firstW, firstH, id); err != nil {
				Error(c, http.StatusInternalServerError, 50001, "数据库错误")
				return
			}
		} else {
			page, err := ensureDefaultPage(tx, id)
			if err != nil {
				Error(c, http.StatusInternalServerError, 50001, "数据库错误")
				return
			}
			defaultPageID = page.ID
			pageIDMap[page.ID] = page.ID
			if req.BgImage != nil || req.Width != nil || req.Height != nil {
				bg := page.BgImage
				w, h := page.Width, page.Height
				if req.BgImage != nil {
					bg = *req.BgImage
				}
				if req.Width != nil {
					w = *req.Width
				}
				if req.Height != nil {
					h = *req.Height
				}
				if _, err := tx.Exec(`UPDATE template_pages SET bg_image=?, width=?, height=? WHERE id=?`, bg, w, h, page.ID); err != nil {
					Error(c, http.StatusInternalServerError, 50001, "数据库错误")
					return
				}
			}
		}

		resolvePageID := func(raw int64) int64 {
			if raw != 0 {
				if mapped, ok := pageIDMap[raw]; ok {
					return mapped
				}
			}
			return defaultPageID
		}

		if req.Controls != nil {
			if _, err := tx.Exec("DELETE FROM template_controls WHERE template_id=?", id); err != nil {
				Error(c, http.StatusInternalServerError, 50001, "数据库错误")
				return
			}
			stmt, err := tx.Prepare(`INSERT INTO template_controls
				(id, template_id, page_id, label, type, x, y, width, height, font_size, font_family, required, preview_text, check_size, sort_order)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
			if err != nil {
				Error(c, http.StatusInternalServerError, 50001, "数据库错误")
				return
			}
			defer stmt.Close()
			for i, ctl := range *req.Controls {
				ctl.TemplateID = id
				ctl.SortOrder = i
				ctl.PageID = resolvePageID(ctl.PageID)
				if _, err := stmt.Exec(
					ctl.ID, ctl.TemplateID, ctl.PageID, ctl.Label, ctl.Type, ctl.X, ctl.Y, ctl.Width, ctl.Height,
					ctl.FontSize, ctl.FontFamily, boolToInt(&ctl.Required), ctl.PreviewText, ctl.CheckSize, ctl.SortOrder); err != nil {
					Error(c, http.StatusInternalServerError, 50001, "数据库错误")
					return
				}
			}
		} else if req.Pages != nil {
			if _, err := tx.Exec(`UPDATE template_controls SET page_id=? WHERE template_id=? AND page_id NOT IN (SELECT id FROM template_pages WHERE template_id=?)`,
				defaultPageID, id, id); err != nil {
				Error(c, http.StatusInternalServerError, 50001, "数据库错误")
				return
			}
		}

		if req.Rules != nil {
			if _, err := tx.Exec("DELETE FROM template_rules WHERE template_id=?", id); err != nil {
				Error(c, http.StatusInternalServerError, 50001, "数据库错误")
				return
			}
			stmt, err := tx.Prepare(`INSERT INTO template_rules (id, template_id, type, name, target, config_json, sort_order) VALUES (?, ?, ?, ?, ?, ?, ?)`)
			if err != nil {
				Error(c, http.StatusInternalServerError, 50001, "数据库错误")
				return
			}
			defer stmt.Close()
			for i, rule := range *req.Rules {
				rule.TemplateID = id
				rule.SortOrder = i
				configJSON := "{}"
				if rule.Config != nil {
					b, _ := json.Marshal(rule.Config)
					configJSON = string(b)
				}
				if _, err := stmt.Exec(
					rule.ID, rule.TemplateID, rule.Type, rule.Name, rule.Target, configJSON, rule.SortOrder); err != nil {
					Error(c, http.StatusInternalServerError, 50001, "数据库错误")
					return
				}
			}
		}

		if req.Handwriting != nil {
			// Read existing handwriting and merge with incoming values
			existing := models.DefaultHandwriting()
			var ef string
			var ep float64
			var epo float64
			var efc, edc float64
			var egt, ebd, ecj, ecr, eimn, eimx, ecs, eisc, esc, esm, esb, ecb float64
			err := tx.QueryRow(`SELECT COALESCE(font_family,'sans-serif'), paper_enabled, paper_opacity, fiber_count, dot_count,
				global_tilt, baseline_drift, char_jitter, char_rotation,
				ink_opacity_min, ink_opacity_max, char_spacing,
				ink_spots_enabled, ink_spots_chance, ink_spots_max,
				shadow_blur, checkbox_enabled
				FROM template_handwriting WHERE template_id=?`, id).Scan(
				&ef, &ep, &epo, &efc, &edc,
				&egt, &ebd, &ecj, &ecr, &eimn, &eimx, &ecs, &eisc, &esc, &esm, &esb, &ecb)
			if err == nil {
				existing.FontFamily = models.SP(ef)
				bp := ep != 0
				existing.PaperEnabled = &bp
				existing.PaperOpacity = models.FP(epo)
				existing.FiberCount = models.IP(int(efc))
				existing.DotCount = models.IP(int(edc))
				existing.GlobalTilt = models.FP(egt)
				existing.BaselineDrift = models.FP(ebd)
				existing.CharJitter = models.FP(ecj)
				existing.CharRotation = models.FP(ecr)
				existing.InkOpacityMin = models.FP(eimn)
				existing.InkOpacityMax = models.FP(eimx)
				existing.CharSpacing = models.FP(ecs)
				existing.InkSpotsEnabled = boolPtr(int(eisc))
				existing.InkSpotsChance = models.FP(esc)
				existing.InkSpotsMax = models.IP(int(esm))
				existing.ShadowBlur = models.FP(esb)
				existing.CheckboxEnabled = boolPtr(int(ecb))
			}
			hw := existing.Merge(*req.Handwriting)
			// Try UPDATE first; if no row exists, INSERT
			res, updErr := tx.Exec(`UPDATE template_handwriting SET
				font_family=?, paper_enabled=?, paper_opacity=?, fiber_count=?, dot_count=?,
				global_tilt=?, baseline_drift=?, char_jitter=?, char_rotation=?,
				ink_opacity_min=?, ink_opacity_max=?, char_spacing=?,
				ink_spots_enabled=?, ink_spots_chance=?, ink_spots_max=?,
				shadow_blur=?, checkbox_enabled=?, updated_at=CURRENT_TIMESTAMP
				WHERE template_id=?`,
				hw.FontFamily,
				boolToInt(hw.PaperEnabled), hw.PaperOpacity, hw.FiberCount, hw.DotCount,
				hw.GlobalTilt, hw.BaselineDrift, hw.CharJitter, hw.CharRotation,
				hw.InkOpacityMin, hw.InkOpacityMax, hw.CharSpacing,
				boolToInt(hw.InkSpotsEnabled), hw.InkSpotsChance, hw.InkSpotsMax,
				hw.ShadowBlur, boolToInt(hw.CheckboxEnabled), id)
			if updErr != nil {
				Error(c, http.StatusInternalServerError, 50001, "数据库错误")
				return
			}
			affected, _ := res.RowsAffected()
			if affected == 0 {
				if _, err := tx.Exec(`INSERT INTO template_handwriting
					(template_id, font_family, paper_enabled, paper_opacity, fiber_count, dot_count,
					 global_tilt, baseline_drift, char_jitter, char_rotation,
					 ink_opacity_min, ink_opacity_max, char_spacing,
					 ink_spots_enabled, ink_spots_chance, ink_spots_max,
					 shadow_blur, checkbox_enabled)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					id, hw.FontFamily,
					boolToInt(hw.PaperEnabled), hw.PaperOpacity, hw.FiberCount, hw.DotCount,
					hw.GlobalTilt, hw.BaselineDrift, hw.CharJitter, hw.CharRotation,
					hw.InkOpacityMin, hw.InkOpacityMax, hw.CharSpacing,
					boolToInt(hw.InkSpotsEnabled), hw.InkSpotsChance, hw.InkSpotsMax,
					hw.ShadowBlur, boolToInt(hw.CheckboxEnabled)); err != nil {
					Error(c, http.StatusInternalServerError, 50001, "数据库错误")
					return
				}
			}
		}

		if err := tx.Commit(); err != nil {
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}
		Success(c, nil)
	}
}

func DeleteTemplateHandler(db *sql.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil {
			Error(c, http.StatusBadRequest, 40001, "参数校验失败")
			return
		}
		result, err := db.Exec("UPDATE templates SET deleted_at = CURRENT_TIMESTAMP WHERE id = ? AND deleted_at IS NULL", id)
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

func UploadTemplateFileHandler(db *sql.DB, bgImageDir string) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil {
			Error(c, http.StatusBadRequest, 40001, "参数校验失败")
			return
		}
		var exists int
		db.QueryRow("SELECT COUNT(*) FROM templates WHERE id = ? AND deleted_at IS NULL", id).Scan(&exists)
		if exists == 0 {
			Error(c, http.StatusNotFound, 40003, "资源不存在")
			return
		}
		file, header, err := c.Request.FormFile("file")
		if err != nil {
			Error(c, http.StatusBadRequest, 40001, "参数校验失败")
			return
		}
		defer file.Close()

		ext := strings.ToLower(filepath.Ext(header.Filename))
		if ext != ".png" && ext != ".jpg" && ext != ".jpeg" && ext != ".pdf" {
			Error(c, http.StatusBadRequest, 40002, "文件格式不支持")
			return
		}

		appendMode := c.PostForm("append") == "1"
		dir := filepath.Join(bgImageDir, fmt.Sprintf("%d", id))
		if err := os.MkdirAll(dir, 0755); err != nil {
			Error(c, http.StatusInternalServerError, 50002, "文件写入失败")
			return
		}
		pagesDir := filepath.Join(dir, "pages")
		stamp := time.Now().UnixNano()

		type uploadedPage struct {
			Rel    string
			Target string
			Width  int
			Height int
		}
		var uploaded []uploadedPage
		cleanupFiles := func() {
			for _, p := range uploaded {
				os.Remove(p.Target)
			}
		}

		if ext == ".pdf" {
			tmpPath := filepath.Join(dir, fmt.Sprintf("_tmp_upload_%d.pdf", stamp))
			tmp, err := os.Create(tmpPath)
			if err != nil {
				Error(c, http.StatusInternalServerError, 50002, "文件写入失败")
				return
			}
			if _, err := io.Copy(tmp, file); err != nil {
				tmp.Close()
				os.Remove(tmpPath)
				Error(c, http.StatusInternalServerError, 50002, "文件写入失败")
				return
			}
			tmp.Close()

			tmpPagesDir, err := os.MkdirTemp(dir, "pdf-")
			if err != nil {
				os.Remove(tmpPath)
				Error(c, http.StatusInternalServerError, 50002, "文件写入失败")
				return
			}
			images, err := core.PDFToImages(tmpPath, tmpPagesDir)
			os.Remove(tmpPath)
			if err != nil {
				os.RemoveAll(tmpPagesDir)
				Error(c, http.StatusInternalServerError, 50003, "PDF 转换失败")
				return
			}
			if len(images) == 0 {
				os.RemoveAll(tmpPagesDir)
				Error(c, http.StatusInternalServerError, 50003, "PDF 转换失败: 无页面")
				return
			}

			if !appendMode {
				os.RemoveAll(pagesDir)
			}
			if err := os.MkdirAll(pagesDir, 0755); err != nil {
				os.RemoveAll(tmpPagesDir)
				Error(c, http.StatusInternalServerError, 50002, "文件写入失败")
				return
			}
			for i, imgPath := range images {
				fileName := fmt.Sprintf("page_%d.png", i+1)
				if appendMode {
					fileName = fmt.Sprintf("page_%d_%d.png", stamp, i+1)
				}
				target := filepath.Join(pagesDir, fileName)
				if err := os.Rename(imgPath, target); err != nil {
					cleanupFiles()
					os.RemoveAll(tmpPagesDir)
					Error(c, http.StatusInternalServerError, 50002, "文件写入失败")
					return
				}
				w, h := imageDimensions(target)
				uploaded = append(uploaded, uploadedPage{
					Rel:    fmt.Sprintf("bg_images/%d/pages/%s", id, fileName),
					Target: target,
					Width:  w,
					Height: h,
				})
			}
			os.RemoveAll(tmpPagesDir)
		} else {
			fileName := fmt.Sprintf("bg%s", ext)
			if appendMode {
				fileName = fmt.Sprintf("bg_%d%s", stamp, ext)
			}
			outPath := filepath.Join(dir, fileName)
			out, err := os.Create(outPath)
			if err != nil {
				Error(c, http.StatusInternalServerError, 50002, "文件写入失败")
				return
			}
			if _, err := io.Copy(out, file); err != nil {
				out.Close()
				os.Remove(outPath)
				Error(c, http.StatusInternalServerError, 50002, "文件写入失败")
				return
			}
			out.Close()
			w, h := imageDimensions(outPath)
			uploaded = append(uploaded, uploadedPage{
				Rel:    fmt.Sprintf("bg_images/%d/%s", id, fileName),
				Target: outPath,
				Width:  w,
				Height: h,
			})
		}

		tx, err := db.Begin()
		if err != nil {
			cleanupFiles()
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}
		defer tx.Rollback()

		existingPages, err := queryPages(tx, id)
		if err != nil {
			cleanupFiles()
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}
		if appendMode && len(existingPages) == 1 && existingPages[0].BgImage == "" {
			if _, err := tx.Exec("DELETE FROM template_pages WHERE id=?", existingPages[0].ID); err != nil {
				cleanupFiles()
				Error(c, http.StatusInternalServerError, 50001, "数据库错误")
				return
			}
			existingPages = nil
		}
		effectiveAppend := appendMode && len(existingPages) > 0
		startIndex := 0
		if effectiveAppend {
			startIndex = len(existingPages)
		} else {
			if _, err := tx.Exec("DELETE FROM template_pages WHERE template_id=?", id); err != nil {
				cleanupFiles()
				Error(c, http.StatusInternalServerError, 50001, "数据库错误")
				return
			}
		}

		var firstNewPageID int64
		for i, p := range uploaded {
			idx := startIndex + i
			res, err := tx.Exec(`INSERT INTO template_pages (template_id, page_index, name, bg_image, width, height)
				VALUES (?, ?, ?, ?, ?, ?)`,
				id, idx, fmt.Sprintf("第 %d 页", idx+1), p.Rel, p.Width, p.Height)
			if err != nil {
				cleanupFiles()
				Error(c, http.StatusInternalServerError, 50001, "数据库错误")
				return
			}
			if i == 0 {
				firstNewPageID, _ = res.LastInsertId()
			}
		}

		if !effectiveAppend {
			if _, err := tx.Exec("UPDATE templates SET bg_image=?, width=?, height=? WHERE id=?",
				uploaded[0].Rel, uploaded[0].Width, uploaded[0].Height, id); err != nil {
				cleanupFiles()
				Error(c, http.StatusInternalServerError, 50001, "数据库错误")
				return
			}
			if _, err := tx.Exec("UPDATE template_controls SET page_id=? WHERE template_id=?", firstNewPageID, id); err != nil {
				cleanupFiles()
				Error(c, http.StatusInternalServerError, 50001, "数据库错误")
				return
			}
		}

		if err := tx.Commit(); err != nil {
			cleanupFiles()
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}

		pages, err := queryPages(db, id)
		if err != nil {
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}
		var bgImage string
		db.QueryRow("SELECT COALESCE(bg_image,'') FROM templates WHERE id=?", id).Scan(&bgImage)
		allPages := make([]string, 0, len(uploaded))
		for _, p := range uploaded {
			allPages = append(allPages, p.Rel)
		}
		Success(c, gin.H{"bg_image": bgImage, "pages": pages, "all_pages": allPages})
	}
}

func imageDimensions(path string) (int, int) {
	f, err := os.Open(path)
	if err != nil {
		return 800, 1000
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return 800, 1000
	}
	return cfg.Width, cfg.Height
}

func ExportTemplateHandler(db *sql.DB, bgImageDir string, fontsDir string) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil {
			Error(c, http.StatusBadRequest, 40001, "参数校验失败")
			return
		}
		var t models.Template
		err = db.QueryRow("SELECT id, name, COALESCE(bg_image,''), width, height, created_at FROM templates WHERE id = ? AND deleted_at IS NULL", id).
			Scan(&t.ID, &t.Name, &t.BgImage, &t.Width, &t.Height, &t.CreatedAt)
		if err == sql.ErrNoRows {
			Error(c, http.StatusNotFound, 40003, "资源不存在")
			return
		}
		if err != nil {
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}

		pages, err := queryPages(db, id)
		if err != nil {
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}
		if len(pages) == 0 {
			page, err := ensureDefaultPage(db, id)
			if err != nil {
				Error(c, http.StatusInternalServerError, 50001, "数据库错误")
				return
			}
			pages = []models.TemplatePage{page}
		}
		controls := queryControls(db, id)
		rules := queryRules(db, id)
		hw := queryHandwriting(db, id)

		buf := new(bytes.Buffer)
		w := zip.NewWriter(buf)

		pageIndexByID := make(map[int64]int, len(pages))
		exportPages := make([]map[string]interface{}, 0, len(pages))
		pageZipPaths := make(map[int]string, len(pages))
		pageFiles := make(map[int][]byte, len(pages))
		for i, p := range pages {
			pageIndexByID[p.ID] = i
			zipPath := ""
			if p.BgImage != "" {
				bgPath := resolveBgPath(bgImageDir, p.BgImage)
				if bgPath != "" {
					if bgData, err := os.ReadFile(bgPath); err == nil {
						ext := filepath.Ext(p.BgImage)
						if ext == "" {
							ext = ".png"
						}
						zipPath = fmt.Sprintf("pages/page_%d%s", i+1, ext)
						pageZipPaths[i] = zipPath
						pageFiles[i] = bgData
					}
				}
			}
			exportPages = append(exportPages, map[string]interface{}{
				"page_index": i,
				"name":       p.Name,
				"bg_image":   zipPath,
				"width":      p.Width,
				"height":     p.Height,
			})
		}
		exportControls := make([]models.Control, len(controls))
		copy(exportControls, controls)
		for i := range exportControls {
			idx, ok := pageIndexByID[exportControls[i].PageID]
			if !ok {
				idx = 0
			}
			exportControls[i].PageID = int64(idx)
		}
		exportData := map[string]interface{}{
			"export_version": "3.0",
			"exported_at":    time.Now().UTC().Format(time.RFC3339),
			"template": map[string]interface{}{
				"name":     t.Name,
				"bg_image": pages[0].BgImage,
				"width":    pages[0].Width,
				"height":   pages[0].Height,
				"pages":    exportPages,
				"controls": exportControls,
				"rules":    rules,
			},
		}
		if hw != nil {
			exportData["handwriting"] = hw
		}
		exportJSON, _ := json.MarshalIndent(exportData, "", "  ")
		f, _ := w.Create("template.json")
		f.Write(exportJSON)

		for i := range pages {
			data, ok := pageFiles[i]
			if !ok {
				continue
			}
			bgEntry, err := w.Create(pageZipPaths[i])
			if err == nil {
				bgEntry.Write(data)
			}
		}

		fontFamilies := make(map[string]bool)
		for _, ctl := range controls {
			if ctl.FontFamily != "" {
				fontFamilies[ctl.FontFamily] = true
			}
		}

		if len(fontFamilies) > 0 {
			var fontsMeta []map[string]interface{}
			rows, err := db.Query("SELECT id, filename, display_name, original_filename FROM fonts WHERE deleted_at IS NULL")
			if err == nil {
				defer rows.Close()
				for rows.Next() {
					var f models.Font
					if err := rows.Scan(&f.ID, &f.Filename, &f.DisplayName, &f.OriginalFilename); err != nil {
						continue
					}
					if !fontFamilies[f.DisplayName] {
						continue
					}
					fontPath := filepath.Join(fontsDir, f.Filename)
					if fontData, err := os.ReadFile(fontPath); err == nil {
						fontEntry, _ := w.Create("fonts/" + f.Filename)
						fontEntry.Write(fontData)
					}
					fontsMeta = append(fontsMeta, map[string]interface{}{
						"id":                f.ID,
						"filename":          f.Filename,
						"display_name":      f.DisplayName,
						"original_filename": f.OriginalFilename,
					})
				}
			}
			if len(fontsMeta) > 0 {
				fontsJSON, _ := json.MarshalIndent(fontsMeta, "", "  ")
				ff, _ := w.Create("fonts.json")
				ff.Write(fontsJSON)
			}
		}

		w.Close()

		asciiName := strings.Map(func(r rune) rune {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
				return r
			}
			return '_'
		}, t.Name)
		if asciiName == "" {
			asciiName = "template"
		}
		asciiFilename := fmt.Sprintf("%s_%d.zip", asciiName, id)

		utf8Filename := fmt.Sprintf("%s_%d.zip", t.Name, id)
		encodedName := (&url.URL{Path: utf8Filename}).RequestURI()

		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, asciiFilename, encodedName))
		c.Data(http.StatusOK, "application/zip", buf.Bytes())
	}
}

func ImportTemplateHandler(db *sql.DB, bgImageDir string) gin.HandlerFunc {
	return func(c *gin.Context) {
		file, header, err := c.Request.FormFile("file")
		if err != nil {
			Error(c, http.StatusBadRequest, 40001, "参数校验失败")
			return
		}
		defer file.Close()

		if !strings.HasSuffix(strings.ToLower(header.Filename), ".zip") {
			Error(c, http.StatusBadRequest, 40002, "仅支持 ZIP 文件导入")
			return
		}

		zipReader, err := zip.NewReader(file, header.Size)
		if err != nil {
			Error(c, http.StatusBadRequest, 40002, "无效的 ZIP 文件")
			return
		}

		var templateJSON []byte
		var bgImageData []byte
		var bgImageName string
		pageFiles := make(map[string][]byte)
		var fontsData map[string][]byte
		var fontsMetaJSON []byte

		for _, f := range zipReader.File {
			if f.Name == "template.json" {
				rc, err := f.Open()
				if err != nil {
					Error(c, http.StatusInternalServerError, 50002, "ZIP 读取失败")
					return
				}
				templateJSON, _ = io.ReadAll(rc)
				rc.Close()
			} else if strings.HasPrefix(f.Name, "pages/") && !strings.HasSuffix(f.Name, "/") {
				rc, err := f.Open()
				if err != nil {
					continue
				}
				data, _ := io.ReadAll(rc)
				rc.Close()
				pageFiles[f.Name] = data
			} else if strings.HasPrefix(f.Name, "bg_image/") && !strings.HasSuffix(f.Name, "/") {
				rc, err := f.Open()
				if err != nil {
					continue
				}
				bgImageData, _ = io.ReadAll(rc)
				rc.Close()
				bgImageName = filepath.Base(f.Name)
			} else if strings.HasPrefix(f.Name, "fonts/") && !strings.HasSuffix(f.Name, "/") {
				if fontsData == nil {
					fontsData = make(map[string][]byte)
				}
				rc, err := f.Open()
				if err != nil {
					continue
				}
				data, _ := io.ReadAll(rc)
				rc.Close()
				fontsData[filepath.Base(f.Name)] = data
			} else if f.Name == "fonts.json" {
				rc, err := f.Open()
				if err != nil {
					continue
				}
				fontsMetaJSON, _ = io.ReadAll(rc)
				rc.Close()
			}
		}

		if templateJSON == nil {
			Error(c, http.StatusBadRequest, 40002, "ZIP 中未找到 template.json")
			return
		}

		var exportData map[string]interface{}
		if err := json.Unmarshal(templateJSON, &exportData); err != nil {
			Error(c, http.StatusBadRequest, 40002, "template.json 格式无效")
			return
		}

		tmplData, ok := exportData["template"].(map[string]interface{})
		if !ok {
			tmplData = exportData
		}

		name, _ := tmplData["name"].(string)
		if name == "" {
			name = "导入的模板"
		}
		width := 800
		if v, ok := tmplData["width"].(float64); ok {
			width = int(v)
		}
		height := 1000
		if v, ok := tmplData["height"].(float64); ok {
			height = int(v)
		}

		var controls []models.Control
		if controlsRaw, ok := tmplData["controls"].([]interface{}); ok {
			for _, c := range controlsRaw {
				if cm, ok := c.(map[string]interface{}); ok {
					ctl := models.Control{}
					if v, ok := cm["id"].(string); ok {
						ctl.ID = v
					}
					if v, ok := cm["label"].(string); ok {
						ctl.Label = v
					}
					if v, ok := cm["type"].(string); ok {
						ctl.Type = v
					}
					if v, ok := cm["x"].(float64); ok {
						ctl.X = v
					}
					if v, ok := cm["y"].(float64); ok {
						ctl.Y = v
					}
					if v, ok := cm["width"].(float64); ok {
						ctl.Width = v
					}
					if v, ok := cm["height"].(float64); ok {
						ctl.Height = v
					}
					if v, ok := cm["font_size"].(float64); ok {
						ctl.FontSize = int(v)
					}
					if v, ok := cm["font_family"].(string); ok {
						ctl.FontFamily = v
					}
					if v, ok := cm["required"].(bool); ok {
						ctl.Required = v
					}
					if v, ok := cm["preview_text"].(string); ok {
						ctl.PreviewText = v
					}
					if v, ok := cm["check_size"].(float64); ok {
						ctl.CheckSize = int(v)
					}
					if v, ok := cm["page_id"].(float64); ok {
						ctl.PageID = int64(v)
					}
					controls = append(controls, ctl)
				}
			}
		}

		type ImportedPage struct {
			Name   string
			Width  int
			Height int
			Data   []byte
			Ext    string
		}
		importedPages := []ImportedPage{}
		if pagesRaw, ok := tmplData["pages"].([]interface{}); ok && len(pagesRaw) > 0 {
			for i, p := range pagesRaw {
				pm, ok := p.(map[string]interface{})
				if !ok {
					continue
				}
				pg := ImportedPage{Width: width, Height: height, Ext: ".png"}
				if v, ok := pm["name"].(string); ok && v != "" {
					pg.Name = v
				}
				if v, ok := pm["width"].(float64); ok && v > 0 {
					pg.Width = int(v)
				}
				if v, ok := pm["height"].(float64); ok && v > 0 {
					pg.Height = int(v)
				}
				bgName, _ := pm["bg_image"].(string)
				if bgName != "" {
					if data, ok := pageFiles[bgName]; ok {
						pg.Data = data
						if ext := filepath.Ext(bgName); ext != "" {
							pg.Ext = ext
						}
					}
				}
				if pg.Data == nil {
					prefix := fmt.Sprintf("pages/page_%d", i+1)
					for name, data := range pageFiles {
						if strings.HasPrefix(name, prefix) {
							pg.Data = data
							if ext := filepath.Ext(name); ext != "" {
								pg.Ext = ext
							}
							break
						}
					}
				}
				if pg.Data == nil && i == 0 && len(bgImageData) > 0 {
					pg.Data = bgImageData
					if ext := filepath.Ext(bgImageName); ext != "" {
						pg.Ext = ext
					}
				}
				if pg.Name == "" {
					pg.Name = fmt.Sprintf("第 %d 页", i+1)
				}
				importedPages = append(importedPages, pg)
			}
		}
		if len(importedPages) == 0 {
			pg := ImportedPage{
				Name:   "第 1 页",
				Width:  width,
				Height: height,
				Data:   bgImageData,
				Ext:    ".png",
			}
			if ext := filepath.Ext(bgImageName); ext != "" {
				pg.Ext = ext
			}
			importedPages = append(importedPages, pg)
		}
		if len(importedPages) > 0 {
			if importedPages[0].Width > 0 {
				width = importedPages[0].Width
			}
			if importedPages[0].Height > 0 {
				height = importedPages[0].Height
			}
		}

		type ImportedRule struct {
			ID         string      `json:"id"`
			Type       string      `json:"type"`
			Name       string      `json:"name"`
			Target     string      `json:"target"`
			ConfigJSON string      `json:"-"`
			Config     interface{} `json:"config"`
		}
		var rules []ImportedRule
		if rulesRaw, ok := tmplData["rules"].([]interface{}); ok {
			for _, r := range rulesRaw {
				if rm, ok := r.(map[string]interface{}); ok {
					ir := ImportedRule{}
					if v, ok := rm["id"].(string); ok {
						ir.ID = v
					}
					if v, ok := rm["type"].(string); ok {
						ir.Type = v
					}
					if v, ok := rm["name"].(string); ok {
						ir.Name = v
					}
					if v, ok := rm["target"].(string); ok {
						ir.Target = v
					}
					if cfg, ok := rm["config"]; ok {
						cfgJSON, _ := json.Marshal(cfg)
						ir.ConfigJSON = string(cfgJSON)
						ir.Config = cfg
					}
					rules = append(rules, ir)
				}
			}
		}

		tx, err := db.Begin()
		if err != nil {
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}
		defer tx.Rollback()

		var tmplID int64
		var bgImageURL string
		// Check if template with same name already exists
		var existingID int64
		err = tx.QueryRow("SELECT id FROM templates WHERE name = ? AND deleted_at IS NULL", name).Scan(&existingID)
		if err == sql.ErrNoRows {
			// Template name doesn't exist, create new
			result, err := tx.Exec("INSERT INTO templates (name, width, height, bg_image) VALUES (?, ?, ?, ?)",
				name, width, height, "")
			if err != nil {
				Error(c, http.StatusInternalServerError, 50001, "数据库错误")
				return
			}
			tmplID, _ = result.LastInsertId()
		} else if err == nil {
			// Template name exists, update existing template
			tmplID = existingID
			if _, err := tx.Exec("UPDATE templates SET width=?, height=?, bg_image=? WHERE id=?",
				width, height, "", tmplID); err != nil {
				Error(c, http.StatusInternalServerError, 50001, "数据库错误")
				return
			}
			// Clear existing pages, controls, rules, and handwriting for this template
			tx.Exec("DELETE FROM template_pages WHERE template_id=?", tmplID)
			tx.Exec("DELETE FROM template_controls WHERE template_id=?", tmplID)
			tx.Exec("DELETE FROM template_rules WHERE template_id=?", tmplID)
			tx.Exec("DELETE FROM template_handwriting WHERE template_id=?", tmplID)
		} else {
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}

		pageIDs := make([]int64, len(importedPages))
		pageRel := ""
		for i, pg := range importedPages {
			if len(pg.Data) > 0 {
				pagesDir := filepath.Join(bgImageDir, fmt.Sprintf("%d", tmplID), "pages")
				if err := os.MkdirAll(pagesDir, 0755); err != nil {
					Error(c, http.StatusInternalServerError, 50002, "文件写入失败")
					return
				}
				ext := pg.Ext
				if ext == "" {
					ext = ".png"
				}
				fileName := fmt.Sprintf("page_%d%s", i+1, ext)
				if err := os.WriteFile(filepath.Join(pagesDir, fileName), pg.Data, 0644); err != nil {
					Error(c, http.StatusInternalServerError, 50002, "文件写入失败")
					return
				}
				pageRel = fmt.Sprintf("bg_images/%d/pages/%s", tmplID, fileName)
			} else {
				pageRel = ""
			}
			w, h := pg.Width, pg.Height
			if w <= 0 {
				w = 800
			}
			if h <= 0 {
				h = 1000
			}
			res, err := tx.Exec(`INSERT INTO template_pages (template_id, page_index, name, bg_image, width, height)
				VALUES (?, ?, ?, ?, ?, ?)`, tmplID, i, pg.Name, pageRel, w, h)
			if err != nil {
				Error(c, http.StatusInternalServerError, 50001, "数据库错误")
				return
			}
			pageIDs[i], _ = res.LastInsertId()
			if i == 0 {
				bgImageURL = pageRel
				width, height = w, h
			}
		}
		if _, err := tx.Exec("UPDATE templates SET width=?, height=?, bg_image=? WHERE id=?",
			width, height, bgImageURL, tmplID); err != nil {
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}

		hw := models.DefaultHandwriting()
		if hwRaw, ok := exportData["handwriting"].(map[string]interface{}); ok {
			if v, ok := hwRaw["font_family"].(string); ok {
				hw.FontFamily = &v
			}
			if v, ok := hwRaw["paper_enabled"].(bool); ok {
				hw.PaperEnabled = &v
			}
			if v, ok := hwRaw["paper_opacity"].(float64); ok {
				hw.PaperOpacity = &v
			}
			if v, ok := hwRaw["fiber_count"].(float64); ok {
				n := int(v)
				hw.FiberCount = &n
			}
			if v, ok := hwRaw["dot_count"].(float64); ok {
				n := int(v)
				hw.DotCount = &n
			}
			if v, ok := hwRaw["global_tilt"].(float64); ok {
				hw.GlobalTilt = &v
			}
			if v, ok := hwRaw["baseline_drift"].(float64); ok {
				hw.BaselineDrift = &v
			}
			if v, ok := hwRaw["char_jitter"].(float64); ok {
				hw.CharJitter = &v
			}
			if v, ok := hwRaw["char_rotation"].(float64); ok {
				hw.CharRotation = &v
			}
			if v, ok := hwRaw["ink_opacity_min"].(float64); ok {
				hw.InkOpacityMin = &v
			}
			if v, ok := hwRaw["ink_opacity_max"].(float64); ok {
				hw.InkOpacityMax = &v
			}
			if v, ok := hwRaw["char_spacing"].(float64); ok {
				hw.CharSpacing = &v
			}
			if v, ok := hwRaw["ink_spots_enabled"].(bool); ok {
				hw.InkSpotsEnabled = &v
			}
			if v, ok := hwRaw["ink_spots_chance"].(float64); ok {
				hw.InkSpotsChance = &v
			}
			if v, ok := hwRaw["ink_spots_max"].(float64); ok {
				n := int(v)
				hw.InkSpotsMax = &n
			}
			if v, ok := hwRaw["shadow_blur"].(float64); ok {
				hw.ShadowBlur = &v
			}
			if v, ok := hwRaw["checkbox_enabled"].(bool); ok {
				hw.CheckboxEnabled = &v
			}
		}
		if _, err := tx.Exec(`INSERT INTO template_handwriting
			(template_id, font_family, paper_enabled, paper_opacity, fiber_count, dot_count,
			 global_tilt, baseline_drift, char_jitter, char_rotation,
			 ink_opacity_min, ink_opacity_max, char_spacing,
			 ink_spots_enabled, ink_spots_chance, ink_spots_max,
			 shadow_blur, checkbox_enabled)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			tmplID, hw.FontFamily,
			boolToInt(hw.PaperEnabled), hw.PaperOpacity, hw.FiberCount, hw.DotCount,
			hw.GlobalTilt, hw.BaselineDrift, hw.CharJitter, hw.CharRotation,
			hw.InkOpacityMin, hw.InkOpacityMax, hw.CharSpacing,
			boolToInt(hw.InkSpotsEnabled), hw.InkSpotsChance, hw.InkSpotsMax,
			hw.ShadowBlur, boolToInt(hw.CheckboxEnabled)); err != nil {
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}

		pageIDForIndex := func(idx int64) int64 {
			if idx >= 0 && int(idx) < len(pageIDs) {
				return pageIDs[idx]
			}
			if len(pageIDs) > 0 {
				return pageIDs[0]
			}
			return 0
		}
		for i, ctl := range controls {
			ctl.PageID = pageIDForIndex(ctl.PageID)
			// Use UPSERT: check if control with same ID exists for this template
			var ctlExists int
			err := tx.QueryRow("SELECT COUNT(*) FROM template_controls WHERE id=? AND template_id=?", ctl.ID, tmplID).Scan(&ctlExists)
			if err != nil {
				Error(c, http.StatusInternalServerError, 50001, "数据库错误")
				return
			}
			if ctlExists > 0 {
				// Update existing control
				if _, err := tx.Exec(`UPDATE template_controls
					SET page_id=?, label=?, type=?, x=?, y=?, width=?, height=?, font_size=?, font_family=?, required=?, preview_text=?, check_size=?, sort_order=?
					WHERE id=? AND template_id=?`,
					ctl.PageID, ctl.Label, ctl.Type, ctl.X, ctl.Y, ctl.Width, ctl.Height,
					ctl.FontSize, ctl.FontFamily, boolToInt(&ctl.Required), ctl.PreviewText, ctl.CheckSize, i,
					ctl.ID, tmplID); err != nil {
					Error(c, http.StatusInternalServerError, 50001, "数据库错误")
					return
				}
			} else {
				// Insert new control
				if _, err := tx.Exec(`INSERT INTO template_controls
					(id, template_id, page_id, label, type, x, y, width, height, font_size, font_family, required, preview_text, check_size, sort_order)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					ctl.ID, tmplID, ctl.PageID, ctl.Label, ctl.Type, ctl.X, ctl.Y, ctl.Width, ctl.Height,
					ctl.FontSize, ctl.FontFamily, boolToInt(&ctl.Required), ctl.PreviewText, ctl.CheckSize, i); err != nil {
					Error(c, http.StatusInternalServerError, 50001, "数据库错误")
					return
				}
			}
		}

		for i, rule := range rules {
			// Use UPSERT: check if rule with same ID exists for this template
			var ruleExists int
			err := tx.QueryRow("SELECT COUNT(*) FROM template_rules WHERE id=? AND template_id=?", rule.ID, tmplID).Scan(&ruleExists)
			if err != nil {
				Error(c, http.StatusInternalServerError, 50001, "数据库错误")
				return
			}
			if ruleExists > 0 {
				// Update existing rule
				if _, err := tx.Exec(`UPDATE template_rules
					SET type=?, name=?, target=?, config_json=?, sort_order=?
					WHERE id=? AND template_id=?`,
					rule.Type, rule.Name, rule.Target, rule.ConfigJSON, i,
					rule.ID, tmplID); err != nil {
					Error(c, http.StatusInternalServerError, 50001, "数据库错误")
					return
				}
			} else {
				// Insert new rule
				if _, err := tx.Exec(`INSERT INTO template_rules
					(id, template_id, type, name, target, config_json, sort_order)
					VALUES (?, ?, ?, ?, ?, ?, ?)`,
					rule.ID, tmplID, rule.Type, rule.Name, rule.Target, rule.ConfigJSON, i); err != nil {
					Error(c, http.StatusInternalServerError, 50001, "数据库错误")
					return
				}
			}
		}

		fontsDir := filepath.Dir(bgImageDir)
		fontsDir = filepath.Join(fontsDir, "fonts")
		if len(fontsData) > 0 {
			os.MkdirAll(fontsDir, 0755)
		}
		var importedFonts []map[string]interface{}
		if len(fontsMetaJSON) > 0 {
			var fontsMeta []map[string]interface{}
			if json.Unmarshal(fontsMetaJSON, &fontsMeta) == nil {
				for _, fm := range fontsMeta {
					filename, _ := fm["filename"].(string)
					displayName, _ := fm["display_name"].(string)
					origName, _ := fm["original_filename"].(string)
					if filename == "" || displayName == "" {
						continue
					}
					if fontData, ok := fontsData[filename]; ok {
						fontPath := filepath.Join(fontsDir, filename)
						os.WriteFile(fontPath, fontData, 0644)
					}
					var existingID int64
					err := tx.QueryRow("SELECT id FROM fonts WHERE display_name=? AND deleted_at IS NULL", displayName).Scan(&existingID)
					if err == sql.ErrNoRows {
						res, err := tx.Exec("INSERT INTO fonts (filename, display_name, original_filename) VALUES (?, ?, ?)",
							filename, displayName, origName)
						if err == nil {
							newID, _ := res.LastInsertId()
							importedFonts = append(importedFonts, map[string]interface{}{
								"id": newID, "display_name": displayName,
							})
						}
					} else if err == nil {
						importedFonts = append(importedFonts, map[string]interface{}{
							"id": existingID, "display_name": displayName,
						})
					}
				}
			}
		}

		if err := tx.Commit(); err != nil {
			Error(c, http.StatusInternalServerError, 50001, "数据库错误")
			return
		}
		Success(c, gin.H{"id": tmplID, "name": name, "imported_fonts": len(importedFonts)})
	}
}

// resolveBgPath resolves the background image path from DB value and bgImageDir.
// DB stores paths like "bg_images/1/pages/page_1.png", bgImageDir is "./data/bg_images".
func resolveBgPath(bgImageDir, dbPath string) string {
	// Try direct join first (works if dbPath is relative like "1/pages/page_1.png")
	direct := filepath.Join(bgImageDir, dbPath)
	if _, err := os.Stat(direct); err == nil {
		return direct
	}
	// Strip "bg_images/" prefix and join with bgImageDir
	stripped := strings.TrimPrefix(dbPath, "bg_images/")
	if stripped != dbPath {
		alt := filepath.Join(bgImageDir, stripped)
		if _, err := os.Stat(alt); err == nil {
			return alt
		}
	}
	// Try absolute path (dbPath might be stored as absolute)
	if _, err := os.Stat(dbPath); err == nil {
		return dbPath
	}
	return ""
}

type dbtx interface {
	QueryRow(query string, args ...interface{}) *sql.Row
	Query(query string, args ...interface{}) (*sql.Rows, error)
	Exec(query string, args ...interface{}) (sql.Result, error)
}

func queryPages(q dbtx, templateID int64) ([]models.TemplatePage, error) {
	rows, err := q.Query(`SELECT id, template_id, page_index, name, bg_image, width, height, created_at
		FROM template_pages WHERE template_id=? ORDER BY page_index, id`, templateID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pages := []models.TemplatePage{}
	for rows.Next() {
		var p models.TemplatePage
		if err := rows.Scan(&p.ID, &p.TemplateID, &p.PageIndex, &p.Name, &p.BgImage, &p.Width, &p.Height, &p.CreatedAt); err != nil {
			return nil, err
		}
		pages = append(pages, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return pages, nil
}

func ensureDefaultPage(q dbtx, templateID int64) (models.TemplatePage, error) {
	pages, err := queryPages(q, templateID)
	if err != nil {
		return models.TemplatePage{}, err
	}
	if len(pages) > 0 {
		return pages[0], nil
	}
	res, err := q.Exec(`INSERT INTO template_pages (template_id, page_index, name, bg_image, width, height)
		SELECT id, 0, '第 1 页', COALESCE(bg_image,''), COALESCE(width,800), COALESCE(height,1000)
		FROM templates WHERE id=?`, templateID)
	if err != nil {
		return models.TemplatePage{}, err
	}
	pageID, _ := res.LastInsertId()
	pages, err = queryPages(q, templateID)
	if err != nil {
		return models.TemplatePage{}, err
	}
	if len(pages) > 0 {
		return pages[0], nil
	}
	return models.TemplatePage{ID: pageID, TemplateID: templateID, PageIndex: 0, Name: "第 1 页", Width: 800, Height: 1000}, nil
}

func queryControls(db *sql.DB, templateID int64) []models.Control {
	rows, err := db.Query(`SELECT id, label, type, x, y, width, height, font_size, font_family, required, preview_text, check_size, page_id
		FROM template_controls WHERE template_id=? ORDER BY sort_order`, templateID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var controls []models.Control
	for rows.Next() {
		var c models.Control
		var required int
		if err := rows.Scan(&c.ID, &c.Label, &c.Type, &c.X, &c.Y, &c.Width, &c.Height, &c.FontSize, &c.FontFamily, &required, &c.PreviewText, &c.CheckSize, &c.PageID); err != nil {
			continue
		}
		c.Required = required == 1
		controls = append(controls, c)
	}
	return controls
}

func queryRules(db *sql.DB, templateID int64) []models.RuleRow {
	rows, err := db.Query(`SELECT id, type, name, target, config_json
		FROM template_rules WHERE template_id=? ORDER BY sort_order`, templateID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var rules []models.RuleRow
	for rows.Next() {
		var r models.RuleRow
		if err := rows.Scan(&r.ID, &r.Type, &r.Name, &r.Target, &r.ConfigJSON); err != nil {
			continue
		}
		var config interface{}
		if r.ConfigJSON != "" && r.ConfigJSON != "{}" {
			json.Unmarshal([]byte(r.ConfigJSON), &config)
		}
		r.Config = config
		rules = append(rules, r)
	}
	return rules
}

func queryHandwriting(db *sql.DB, templateID int64) *models.HandwritingConfig {
	var hw models.HandwritingConfig
	var paperEnabled, inkSpotsEnabled, checkboxEnabled int
	err := db.QueryRow(`SELECT font_family, paper_enabled, paper_opacity, fiber_count, dot_count,
		global_tilt, baseline_drift, char_jitter, char_rotation,
		ink_opacity_min, ink_opacity_max, char_spacing,
		ink_spots_enabled, ink_spots_chance, ink_spots_max,
		shadow_blur, checkbox_enabled
		FROM template_handwriting WHERE template_id=?`, templateID).
		Scan(&hw.FontFamily, &paperEnabled, &hw.PaperOpacity, &hw.FiberCount, &hw.DotCount,
			&hw.GlobalTilt, &hw.BaselineDrift, &hw.CharJitter, &hw.CharRotation,
			&hw.InkOpacityMin, &hw.InkOpacityMax, &hw.CharSpacing,
			&inkSpotsEnabled, &hw.InkSpotsChance, &hw.InkSpotsMax,
			&hw.ShadowBlur, &checkboxEnabled)
	if err != nil {
		return nil
	}
	t1 := paperEnabled == 1
	t2 := inkSpotsEnabled == 1
	t3 := checkboxEnabled == 1
	hw.PaperEnabled = &t1
	hw.InkSpotsEnabled = &t2
	hw.CheckboxEnabled = &t3
	return &hw
}

func boolToInt(b *bool) int {
	if b != nil && *b {
		return 1
	}
	return 0
}

func boolPtr(v int) *bool {
	b := v != 0
	return &b
}
