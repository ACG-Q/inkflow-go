package handlers

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"inkflow-go/internal/core"
	"inkflow-go/internal/models"
)

type SignRequest struct {
	FieldsData    map[string]interface{}    `json:"fields_data"`
	TextLayerData string                    `json:"text_layer_data"`
	Handwriting   *models.HandwritingConfig `json:"handwriting,omitempty"`
	RecordID      int64                     `json:"record_id,omitempty"`
}

type signOutcome struct {
	status  int
	bizCode int
	message string
	data    gin.H
}

type signFlight struct {
	done    chan struct{}
	outcome signOutcome
}

var signFlights sync.Map
var signTemplateLocks sync.Map

func templateSignLock(templateID int64) *sync.Mutex {
	lock, _ := signTemplateLocks.LoadOrStore(templateID, &sync.Mutex{})
	return lock.(*sync.Mutex)
}

func signFlightKey(templateID int64, req SignRequest, fieldsJSON []byte) string {
	h := sha256.New()
	h.Write(fieldsJSON)
	h.Write([]byte{0})
	h.Write([]byte(req.TextLayerData))
	h.Write([]byte{0})
	h.Write([]byte(strconv.FormatInt(req.RecordID, 10)))
	return fmt.Sprintf("%d:%s", templateID, hex.EncodeToString(h.Sum(nil)))
}

func requiredFieldIDs(db *sql.DB, templateID int64) ([]string, error) {
	rows, err := db.Query(`SELECT id FROM template_controls WHERE template_id = ? AND required = 1
		UNION
		SELECT target FROM template_rules WHERE template_id = ? AND type = 'required' AND target != ''`,
		templateID, templateID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func requiredFieldKey(fields map[string]interface{}, fieldIDs []string) map[string]interface{} {
	key := make(map[string]interface{}, len(fieldIDs))
	if len(fieldIDs) == 0 {
		for k, v := range fields {
			key[k] = v
		}
		return key
	}
	for _, id := range fieldIDs {
		if v, ok := fields[id]; ok {
			key[id] = v
		} else {
			key[id] = nil
		}
	}
	return key
}

func findRecordByRequiredKey(db *sql.DB, templateID int64, fieldIDs []string, keyJSON []byte) (int64, error) {
	rows, err := db.Query(`SELECT id, COALESCE(fields_data,'{}') FROM signing_records
		WHERE template_id = ? AND deleted_at IS NULL ORDER BY id DESC`, templateID)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return 0, err
		}
		var stored map[string]interface{}
		if err := json.Unmarshal([]byte(raw), &stored); err != nil {
			continue
		}
		storedKey, err := json.Marshal(requiredFieldKey(stored, fieldIDs))
		if err != nil {
			continue
		}
		if bytes.Equal(storedKey, keyJSON) {
			return id, nil
		}
	}
	return 0, rows.Err()
}

func writePNGFile(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		os.Remove(path)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return err
	}
	return nil
}

func uniqueOutputName(templateID int64) string {
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("signed_%d_%s_%09d.png", templateID, time.Now().Format("20060102_150405"), time.Now().Nanosecond())
	}
	return fmt.Sprintf("signed_%d_%s_%09d_%s.png", templateID, time.Now().Format("20060102_150405"), time.Now().Nanosecond(), hex.EncodeToString(buf))
}

func mergeHandwriting(db *sql.DB, templateID int64, signOverride *models.HandwritingConfig) models.HandwritingConfig {
	merged := models.DefaultHandwriting()

	var globalValue string
	err := db.QueryRow("SELECT value FROM settings WHERE key = 'handwriting'").Scan(&globalValue)
	if err == nil {
		var globalHW models.HandwritingConfig
		if json.Unmarshal([]byte(globalValue), &globalHW) == nil {
			merged = merged.Merge(globalHW)
		}
	}

	var hw models.HandwritingConfig
	var paperEnabled, inkSpotsEnabled, checkboxEnabled int
	err = db.QueryRow(`SELECT font_family, paper_enabled, paper_opacity, fiber_count, dot_count,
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
	if err == nil {
		t1 := paperEnabled == 1
		t2 := inkSpotsEnabled == 1
		t3 := checkboxEnabled == 1
		hw.PaperEnabled = &t1
		hw.InkSpotsEnabled = &t2
		hw.CheckboxEnabled = &t3
		merged = merged.Merge(hw)
	}

	if signOverride != nil {
		merged = merged.Merge(*signOverride)
	}

	return merged
}

func performSign(db *sql.DB, bgImageDir, outputDir string, id int64, req SignRequest, ip string) signOutcome {
	var name string
	var bgImage string
	err := db.QueryRow("SELECT name, COALESCE(bg_image,'') FROM templates WHERE id = ? AND deleted_at IS NULL", id).Scan(&name, &bgImage)
	if err == sql.ErrNoRows {
		return signOutcome{http.StatusNotFound, 40003, "资源不存在", nil}
	}
	if err != nil {
		return signOutcome{http.StatusInternalServerError, 50001, "数据库错误", nil}
	}

	if bgImage == "" {
		return signOutcome{http.StatusBadRequest, 40002, "模板无背景图，请先上传", nil}
	}

	fieldsJSON, _ := json.Marshal(req.FieldsData)

	bgPath := filepath.Join(bgImageDir, bgImage)
	if _, err := os.Stat(bgPath); os.IsNotExist(err) {
		altPath := filepath.Join(bgImageDir, strings.TrimPrefix(bgImage, "bg_images/"))
		if _, err2 := os.Stat(altPath); os.IsNotExist(err2) {
			return signOutcome{http.StatusInternalServerError, 50003, fmt.Sprintf("背景图文件不存在: %s", bgImage), nil}
		}
		bgPath = altPath
	}

	bgFile, err := os.Open(bgPath)
	if err != nil {
		return signOutcome{http.StatusInternalServerError, 50003, "背景图读取失败", nil}
	}
	defer bgFile.Close()

	bgImg, err := png.Decode(bgFile)
	if err != nil {
		return signOutcome{http.StatusInternalServerError, 50003, "背景图解码失败", nil}
	}

	var textLayer image.Image
	if req.TextLayerData != "" && strings.HasPrefix(req.TextLayerData, "data:image/png;base64,") {
		b64Data := strings.TrimPrefix(req.TextLayerData, "data:image/png;base64,")
		imgData, err := base64.StdEncoding.DecodeString(b64Data)
		if err != nil {
			return signOutcome{http.StatusBadRequest, 40001, "文本图层数据无效", nil}
		}
		textLayer, err = png.Decode(strings.NewReader(string(imgData)))
		if err != nil {
			return signOutcome{http.StatusBadRequest, 40001, "文本图层解码失败", nil}
		}
	} else {
		textLayer = image.NewRGBA(bgImg.Bounds())
	}

	bgRGBA := image.NewRGBA(bgImg.Bounds())
	for y := bgImg.Bounds().Min.Y; y < bgImg.Bounds().Max.Y; y++ {
		for x := bgImg.Bounds().Min.X; x < bgImg.Bounds().Max.X; x++ {
			bgRGBA.Set(x, y, bgImg.At(x, y))
		}
	}

	textRGBA := image.NewRGBA(bgImg.Bounds())
	for y := textLayer.Bounds().Min.Y; y < textLayer.Bounds().Max.Y; y++ {
		for x := textLayer.Bounds().Min.X; x < textLayer.Bounds().Max.X; x++ {
			textRGBA.Set(x, y, textLayer.At(x, y))
		}
	}

	finalImg := core.Compose(bgRGBA, textRGBA, id)

	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return signOutcome{http.StatusInternalServerError, 50002, "输出目录创建失败", nil}
	}
	outFileName := uniqueOutputName(id)
	outPath := filepath.Join(outputDir, outFileName)
	if err := writePNGFile(outPath, finalImg); err != nil {
		return signOutcome{http.StatusInternalServerError, 50002, "图片编码失败", nil}
	}

	imageURL := "/static/output/" + outFileName

	lock := templateSignLock(id)
	lock.Lock()
	defer lock.Unlock()

	fieldIDs, err := requiredFieldIDs(db, id)
	if err != nil {
		os.Remove(outPath)
		return signOutcome{http.StatusInternalServerError, 50001, "数据库错误", nil}
	}
	keyJSON, err := json.Marshal(requiredFieldKey(req.FieldsData, fieldIDs))
	if err != nil {
		os.Remove(outPath)
		return signOutcome{http.StatusBadRequest, 40001, "参数校验失败", nil}
	}

	updateID := req.RecordID
	if updateID == 0 {
		existingID, err := findRecordByRequiredKey(db, id, fieldIDs, keyJSON)
		if err != nil {
			os.Remove(outPath)
			return signOutcome{http.StatusInternalServerError, 50001, "数据库错误", nil}
		}
		updateID = existingID
	}

	var recordID int64
	if updateID > 0 {
		var exists int
		err = db.QueryRow("SELECT COUNT(*) FROM signing_records WHERE id = ? AND template_id = ? AND deleted_at IS NULL",
			updateID, id).Scan(&exists)
		if err != nil {
			os.Remove(outPath)
			return signOutcome{http.StatusInternalServerError, 50001, "数据库错误", nil}
		}
		if exists == 0 {
			os.Remove(outPath)
			return signOutcome{http.StatusNotFound, 40003, "资源不存在", nil}
		}
		_, err = db.Exec("UPDATE signing_records SET fields_data = ?, image_url = ?, ip_address = ? WHERE id = ? AND template_id = ? AND deleted_at IS NULL",
			string(fieldsJSON), imageURL, ip, updateID, id)
		if err != nil {
			os.Remove(outPath)
			return signOutcome{http.StatusInternalServerError, 50001, "数据库错误", nil}
		}
		recordID = updateID
	} else {
		result, err := db.Exec("INSERT INTO signing_records (template_id, fields_data, image_url, ip_address) VALUES (?, ?, ?, ?)",
			id, string(fieldsJSON), imageURL, ip)
		if err != nil {
			os.Remove(outPath)
			return signOutcome{http.StatusInternalServerError, 50001, "数据库错误", nil}
		}
		recordID, _ = result.LastInsertId()
	}

	return signOutcome{http.StatusOK, 0, "success", gin.H{
		"record_id": recordID,
		"image_url": imageURL,
	}}
}

func SignHandler(db *sql.DB, bgImageDir string, outputDir string) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil {
			Error(c, http.StatusBadRequest, 40001, "参数校验失败")
			return
		}
		var req SignRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			Error(c, http.StatusBadRequest, 40001, "参数校验失败")
			return
		}

		fieldsJSON, _ := json.Marshal(req.FieldsData)
		key := signFlightKey(id, req, fieldsJSON)

		flight := &signFlight{done: make(chan struct{})}
		actual, loaded := signFlights.LoadOrStore(key, flight)
		if loaded {
			existing := actual.(*signFlight)
			<-existing.done
			if existing.outcome.status != http.StatusOK {
				Error(c, existing.outcome.status, existing.outcome.bizCode, existing.outcome.message)
				return
			}
			Success(c, existing.outcome.data)
			return
		}

		outcome := performSign(db, bgImageDir, outputDir, id, req, c.ClientIP())
		flight.outcome = outcome
		close(flight.done)
		signFlights.Delete(key)

		if outcome.status != http.StatusOK {
			Error(c, outcome.status, outcome.bizCode, outcome.message)
			return
		}
		Success(c, outcome.data)
	}
}
