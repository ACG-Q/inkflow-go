package handlers

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"inkflow-go/internal/models"
	_ "modernc.org/sqlite"
)

func setupDB(t *testing.T) *sql.DB {
	t.Helper()
	dbPath := os.TempDir() + "/inkflow_test_" + t.Name() + ".db"
	os.Remove(dbPath)
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	migrate := []string{
		`CREATE TABLE IF NOT EXISTS templates (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL DEFAULT '未命名模板', bg_image TEXT, width INTEGER DEFAULT 800, height INTEGER DEFAULT 1000, config_json TEXT NOT NULL DEFAULT '{}', created_at DATETIME DEFAULT CURRENT_TIMESTAMP, deleted_at DATETIME DEFAULT NULL)`,
		`CREATE TABLE IF NOT EXISTS template_pages (id INTEGER PRIMARY KEY AUTOINCREMENT, template_id INTEGER NOT NULL REFERENCES templates(id) ON DELETE CASCADE, page_index INTEGER NOT NULL DEFAULT 0, name TEXT NOT NULL DEFAULT '', bg_image TEXT NOT NULL DEFAULT '', width INTEGER NOT NULL DEFAULT 800, height INTEGER NOT NULL DEFAULT 1000, created_at DATETIME DEFAULT CURRENT_TIMESTAMP)`,
		`CREATE TABLE IF NOT EXISTS signing_records (id INTEGER PRIMARY KEY AUTOINCREMENT, template_id INTEGER NOT NULL REFERENCES templates(id), fields_data TEXT, image_url TEXT, image_urls TEXT NOT NULL DEFAULT '[]', ip_address TEXT, created_at DATETIME DEFAULT CURRENT_TIMESTAMP, deleted_at DATETIME DEFAULT NULL)`,
		`CREATE TABLE IF NOT EXISTS fonts (id INTEGER PRIMARY KEY AUTOINCREMENT, filename TEXT NOT NULL, display_name TEXT, original_filename TEXT, file_hash TEXT, created_at DATETIME DEFAULT CURRENT_TIMESTAMP, deleted_at DATETIME DEFAULT NULL)`,
		`CREATE TABLE IF NOT EXISTS admins (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT NOT NULL UNIQUE DEFAULT 'admin', password TEXT NOT NULL, created_at DATETIME DEFAULT CURRENT_TIMESTAMP)`,
		`CREATE TABLE IF NOT EXISTS template_controls (id TEXT PRIMARY KEY, template_id INTEGER NOT NULL REFERENCES templates(id) ON DELETE CASCADE, page_id INTEGER NOT NULL DEFAULT 0, label TEXT NOT NULL DEFAULT '', type TEXT NOT NULL DEFAULT 'textbox', x REAL DEFAULT 0, y REAL DEFAULT 0, width REAL DEFAULT 200, height REAL DEFAULT 40, font_size INTEGER DEFAULT 20, font_family TEXT DEFAULT 'sans-serif', required INTEGER DEFAULT 0, preview_text TEXT DEFAULT '', check_size INTEGER DEFAULT 24, sort_order INTEGER DEFAULT 0, created_at DATETIME DEFAULT CURRENT_TIMESTAMP)`,
		`CREATE TABLE IF NOT EXISTS template_rules (id TEXT PRIMARY KEY, template_id INTEGER NOT NULL REFERENCES templates(id) ON DELETE CASCADE, type TEXT NOT NULL, name TEXT DEFAULT '', target TEXT DEFAULT '', config_json TEXT NOT NULL DEFAULT '{}', sort_order INTEGER DEFAULT 0, created_at DATETIME DEFAULT CURRENT_TIMESTAMP)`,
		`CREATE TABLE IF NOT EXISTS template_handwriting (id INTEGER PRIMARY KEY AUTOINCREMENT, template_id INTEGER NOT NULL UNIQUE REFERENCES templates(id) ON DELETE CASCADE, font_family TEXT DEFAULT 'sans-serif', paper_enabled INTEGER DEFAULT 1, paper_opacity REAL DEFAULT 0.12, fiber_count INTEGER DEFAULT 200, dot_count INTEGER DEFAULT 800, global_tilt REAL DEFAULT 1, baseline_drift REAL DEFAULT 0.8, char_jitter REAL DEFAULT 2, char_rotation REAL DEFAULT 1.5, ink_opacity_min REAL DEFAULT 0.85, ink_opacity_max REAL DEFAULT 1.0, char_spacing REAL DEFAULT 1.5, ink_spots_enabled INTEGER DEFAULT 1, ink_spots_chance REAL DEFAULT 0.15, ink_spots_max INTEGER DEFAULT 2, shadow_blur REAL DEFAULT 0.8, checkbox_enabled INTEGER DEFAULT 1, created_at DATETIME DEFAULT CURRENT_TIMESTAMP, updated_at DATETIME DEFAULT CURRENT_TIMESTAMP)`,
		`CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL DEFAULT '{}')`,
	}
	for _, q := range migrate {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { db.Close(); os.Remove(dbPath) })
	return db
}

func ginRecorder() (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	return c, w
}

func TestHealthCheck(t *testing.T) {
	r := gin.New()
	r.GET("/api/health", func(c *gin.Context) {
		c.JSON(200, gin.H{"code": 0, "message": "ok", "data": nil})
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/health", nil)
	r.ServeHTTP(w, req)

	if w.Code != 200 {
		t.Errorf("expected 200, got %d", w.Code)
	}
	var res map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &res)
	if res["code"].(float64) != 0 {
		t.Errorf("expected code 0, got %v", res["code"])
	}
}

func TestLoginSuccess(t *testing.T) {
	db := setupDB(t)
	InitJWT("test-secret")

	hash, _ := bcrypt.GenerateFromPassword([]byte("testpass"), bcrypt.DefaultCost)
	db.Exec("INSERT INTO admins (username, password) VALUES ('admin', ?)", string(hash))

	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)

	body := strings.NewReader(`{"username":"admin","password":"testpass"}`)
	c.Request = httptest.NewRequest("POST", "/api/auth/login", body)
	c.Request.Header.Set("Content-Type", "application/json")

	LoginHandler(db)(c)

	if w.Code != 200 {
		t.Errorf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var res map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &res)
	if res["code"].(float64) != 0 {
		t.Errorf("expected code 0, got %v", res["code"])
	}
	if res["data"].(map[string]interface{})["token"] == "" {
		t.Error("expected non-empty token")
	}
}

func TestLoginWrongPassword(t *testing.T) {
	db := setupDB(t)
	InitJWT("test-secret")

	hash, _ := bcrypt.GenerateFromPassword([]byte("correct"), bcrypt.DefaultCost)
	db.Exec("INSERT INTO admins (username, password) VALUES ('admin', ?)", string(hash))

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/api/auth/login",
		strings.NewReader(`{"username":"admin","password":"wrong"}`))
	c.Request.Header.Set("Content-Type", "application/json")

	LoginHandler(db)(c)

	if w.Code != 401 {
		t.Errorf("expected 401, got %d", w.Code)
	}
}

func TestAuthMiddleware(t *testing.T) {
	InitJWT("test-secret")

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/api/protected", nil)

	AuthRequired()(c)

	if !c.IsAborted() {
		t.Error("expected request to be aborted")
	}
	if w.Code != 401 {
		t.Errorf("expected 401, got %d", w.Code)
	}
}

func TestCreateAndGetTemplate(t *testing.T) {
	db := setupDB(t)

	// Create template
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/api/templates",
		strings.NewReader(`{"name":"测试模板"}`))
	c.Request.Header.Set("Content-Type", "application/json")

	CreateTemplateHandler(db)(c)

	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var res map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &res)
	if res["code"].(float64) != 0 {
		t.Fatalf("expected code 0, got %v", res["code"])
	}
	id := int(res["data"].(map[string]interface{})["id"].(float64))
	if id == 0 {
		t.Fatal("expected non-zero id")
	}

	// Get template
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Params = gin.Params{{Key: "id", Value: "1"}}
	c2.Request = httptest.NewRequest("GET", "/api/templates/1", nil)

	GetTemplateHandler(db)(c2)

	if w2.Code != 200 {
		t.Errorf("expected 200, got %d: %s", w2.Code, w2.Body.String())
	}
	var tmpl map[string]interface{}
	json.Unmarshal(w2.Body.Bytes(), &tmpl)
	data := tmpl["data"].(map[string]interface{})
	if data["name"] != "测试模板" {
		t.Errorf("expected name '测试模板', got %v", data["name"])
	}
}

func TestUpdateTemplate(t *testing.T) {
	db := setupDB(t)
	db.Exec("INSERT INTO templates (name) VALUES ('old')")

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "id", Value: "1"}}
	c.Request = httptest.NewRequest("PUT", "/api/templates/1",
		strings.NewReader(`{"name":"new","width":800,"height":1000,"controls":[]}`))
	c.Request.Header.Set("Content-Type", "application/json")

	UpdateTemplateHandler(db)(c)

	if w.Code != 200 {
		t.Errorf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var name string
	db.QueryRow("SELECT name FROM templates WHERE id=1").Scan(&name)
	if name != "new" {
		t.Errorf("expected name 'new', got '%s'", name)
	}
}

func TestDeleteTemplate(t *testing.T) {
	db := setupDB(t)
	db.Exec("INSERT INTO templates (name) VALUES ('del')")

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "id", Value: "1"}}
	c.Request = httptest.NewRequest("DELETE", "/api/templates/1", nil)

	DeleteTemplateHandler(db)(c)

	if w.Code != 200 {
		t.Errorf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var deleted string
	db.QueryRow("SELECT deleted_at FROM templates WHERE id=1").Scan(&deleted)
	if deleted == "" {
		t.Error("expected deleted_at to be set")
	}
}

func TestListTemplatesIncludesBgImage(t *testing.T) {
	db := setupDB(t)
	db.Exec("INSERT INTO templates (name, bg_image) VALUES ('with-cover', 'bg_images/3/bg.png')")
	db.Exec("INSERT INTO templates (name) VALUES ('no-cover')")

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/api/templates?page=1&page_size=10", nil)

	ListTemplatesHandler(db)(c)

	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var res struct {
		Data struct {
			Items []struct {
				Name    string `json:"name"`
				BgImage string `json:"bg_image"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	covers := map[string]string{}
	for _, item := range res.Data.Items {
		covers[item.Name] = item.BgImage
	}
	if covers["with-cover"] != "bg_images/3/bg.png" {
		t.Errorf("expected bg_image to be returned, got %q", covers["with-cover"])
	}
	if _, ok := covers["no-cover"]; !ok || covers["no-cover"] != "" {
		t.Errorf("expected empty bg_image for template without cover, got %q", covers["no-cover"])
	}
}

func TestListTemplates(t *testing.T) {
	db := setupDB(t)
	db.Exec("INSERT INTO templates (name) VALUES ('a')")
	db.Exec("INSERT INTO templates (name) VALUES ('b')")

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/api/templates?page=1&page_size=10", nil)

	ListTemplatesHandler(db)(c)

	if w.Code != 200 {
		t.Errorf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var res map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &res)
	data := res["data"].(map[string]interface{})
	items := data["items"].([]interface{})
	if len(items) != 2 {
		t.Errorf("expected 2 items, got %d", len(items))
	}
	if data["total"].(float64) != 2 {
		t.Errorf("expected total 2, got %v", data["total"])
	}
}

func TestSignConcurrentIdenticalRequestsCreateSingleRecord(t *testing.T) {
	db, bgDir, outDir := setupSignTest(t)
	body := `{"fields_data":{"name":"same"}}`
	const workers = 8

	var wg sync.WaitGroup
	results := make([]*httptest.ResponseRecorder, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx] = invokeSign(db, bgDir, outDir, body)
		}(i)
	}
	wg.Wait()

	var firstRecordID, firstImageURL string
	for i, w := range results {
		if w.Code != 200 {
			t.Fatalf("worker %d expected 200, got %d: %s", i, w.Code, w.Body.String())
		}
		var res map[string]interface{}
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		data := res["data"].(map[string]interface{})
		recordID := strconv.FormatInt(int64(data["record_id"].(float64)), 10)
		imageURL := data["image_url"].(string)
		if i == 0 {
			firstRecordID, firstImageURL = recordID, imageURL
			continue
		}
		if recordID != firstRecordID || imageURL != firstImageURL {
			t.Errorf("worker %d returned record %s/%s, want %s/%s", i, recordID, imageURL, firstRecordID, firstImageURL)
		}
	}

	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM signing_records WHERE deleted_at IS NULL").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Errorf("expected 1 signing record, got %d", count)
	}
	files, err := os.ReadDir(outDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Errorf("expected 1 output file, got %d", len(files))
	}
}

func TestSignConcurrentDifferentContentCreatesDistinctFiles(t *testing.T) {
	db, bgDir, outDir := setupSignTest(t)
	bodies := []string{`{"fields_data":{"name":"alpha"}}`, `{"fields_data":{"name":"beta"}}`}

	var wg sync.WaitGroup
	results := make([]*httptest.ResponseRecorder, len(bodies))
	for i, body := range bodies {
		wg.Add(1)
		go func(idx int, payload string) {
			defer wg.Done()
			results[idx] = invokeSign(db, bgDir, outDir, payload)
		}(i, body)
	}
	wg.Wait()

	urls := map[string]bool{}
	for i, w := range results {
		if w.Code != 200 {
			t.Fatalf("request %d expected 200, got %d: %s", i, w.Code, w.Body.String())
		}
		var res map[string]interface{}
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		urls[res["data"].(map[string]interface{})["image_url"].(string)] = true
	}
	if len(urls) != 2 {
		t.Errorf("expected 2 distinct image URLs, got %d", len(urls))
	}
	files, err := os.ReadDir(outDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Errorf("expected 2 output files, got %d", len(files))
	}
}

func TestSignWithRecordIDUpdatesExistingRecord(t *testing.T) {
	db, bgDir, outDir := setupSignTest(t)
	first := invokeSign(db, bgDir, outDir, `{"fields_data":{"name":"first"}}`)
	if first.Code != 200 {
		t.Fatalf("first sign expected 200, got %d: %s", first.Code, first.Body.String())
	}
	var firstRes map[string]interface{}
	json.Unmarshal(first.Body.Bytes(), &firstRes)
	firstData := firstRes["data"].(map[string]interface{})
	recordID := int64(firstData["record_id"].(float64))
	oldURL := firstData["image_url"].(string)

	second := invokeSign(db, bgDir, outDir, fmt.Sprintf(`{"fields_data":{"name":"second"},"record_id":%d}`, recordID))
	if second.Code != 200 {
		t.Fatalf("second sign expected 200, got %d: %s", second.Code, second.Body.String())
	}
	var secondRes map[string]interface{}
	json.Unmarshal(second.Body.Bytes(), &secondRes)
	secondData := secondRes["data"].(map[string]interface{})
	if int64(secondData["record_id"].(float64)) != recordID {
		t.Errorf("expected record_id %d, got %v", recordID, secondData["record_id"])
	}
	newURL := secondData["image_url"].(string)
	if newURL == oldURL {
		t.Errorf("expected new image URL on update, both were %s", newURL)
	}

	var count int
	db.QueryRow("SELECT COUNT(*) FROM signing_records WHERE deleted_at IS NULL").Scan(&count)
	if count != 1 {
		t.Errorf("expected 1 signing record after update, got %d", count)
	}
	var fields string
	db.QueryRow("SELECT fields_data FROM signing_records WHERE id = ?", recordID).Scan(&fields)
	if !strings.Contains(fields, "second") {
		t.Errorf("expected updated fields, got %s", fields)
	}
	files, _ := os.ReadDir(outDir)
	if len(files) < 1 {
		t.Errorf("expected output files to exist, got %d", len(files))
	}
	newName := strings.TrimPrefix(newURL, "/static/output/")
	if _, err := os.Stat(filepath.Join(outDir, newName)); err != nil {
		t.Errorf("expected new output file %s to exist: %v", newName, err)
	}
}

func TestSignUsesRequiredFieldsAsUpdateKey(t *testing.T) {
	db, bgDir, outDir := setupSignTest(t)
	if _, err := db.Exec(`INSERT INTO template_controls (id, template_id, label, type, required) VALUES ('name', 1, '姓名', 'textbox', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO template_controls (id, template_id, label, type, required) VALUES ('note', 1, '备注', 'textbox', 0)`); err != nil {
		t.Fatal(err)
	}

	first := invokeSign(db, bgDir, outDir, `{"fields_data":{"name":"张三","note":"a"}}`)
	if first.Code != 200 {
		t.Fatalf("first sign expected 200, got %d: %s", first.Code, first.Body.String())
	}
	var firstRes map[string]interface{}
	json.Unmarshal(first.Body.Bytes(), &firstRes)
	firstID := int64(firstRes["data"].(map[string]interface{})["record_id"].(float64))

	second := invokeSign(db, bgDir, outDir, `{"fields_data":{"name":"张三","note":"b"}}`)
	if second.Code != 200 {
		t.Fatalf("second sign expected 200, got %d: %s", second.Code, second.Body.String())
	}
	var secondRes map[string]interface{}
	json.Unmarshal(second.Body.Bytes(), &secondRes)
	secondID := int64(secondRes["data"].(map[string]interface{})["record_id"].(float64))
	if secondID != firstID {
		t.Errorf("same required fields should update record %d, got %d", firstID, secondID)
	}

	third := invokeSign(db, bgDir, outDir, `{"fields_data":{"name":"李四","note":"c"}}`)
	if third.Code != 200 {
		t.Fatalf("third sign expected 200, got %d: %s", third.Code, third.Body.String())
	}
	var thirdRes map[string]interface{}
	json.Unmarshal(third.Body.Bytes(), &thirdRes)
	thirdID := int64(thirdRes["data"].(map[string]interface{})["record_id"].(float64))
	if thirdID == firstID {
		t.Errorf("different required fields should create a new record")
	}

	var count int
	db.QueryRow("SELECT COUNT(*) FROM signing_records WHERE deleted_at IS NULL").Scan(&count)
	if count != 2 {
		t.Errorf("expected 2 signing records, got %d", count)
	}
	var fields string
	db.QueryRow("SELECT fields_data FROM signing_records WHERE id = ?", firstID).Scan(&fields)
	if !strings.Contains(fields, `"note":"b"`) {
		t.Errorf("expected updated fields with note=b, got %s", fields)
	}
}

func TestSignConcurrentDifferentDataSameTemplate(t *testing.T) {
	db, bgDir, outDir := setupSignTest(t)
	if _, err := db.Exec(`INSERT INTO template_controls (id, template_id, label, type, required) VALUES ('name', 1, '姓名', 'textbox', 1)`); err != nil {
		t.Fatal(err)
	}
	bodies := []string{`{"fields_data":{"name":"张三"}}`, `{"fields_data":{"name":"李四"}}`}

	var wg sync.WaitGroup
	results := make([]*httptest.ResponseRecorder, len(bodies))
	for i, body := range bodies {
		wg.Add(1)
		go func(idx int, payload string) {
			defer wg.Done()
			results[idx] = invokeSign(db, bgDir, outDir, payload)
		}(i, body)
	}
	wg.Wait()

	ids := map[int64]bool{}
	urls := map[string]bool{}
	for i, w := range results {
		if w.Code != 200 {
			t.Fatalf("request %d expected 200, got %d: %s", i, w.Code, w.Body.String())
		}
		var res map[string]interface{}
		json.Unmarshal(w.Body.Bytes(), &res)
		data := res["data"].(map[string]interface{})
		ids[int64(data["record_id"].(float64))] = true
		urls[data["image_url"].(string)] = true
	}
	if len(ids) != 2 {
		t.Errorf("expected 2 distinct records, got %d", len(ids))
	}
	if len(urls) != 2 {
		t.Errorf("expected 2 distinct image URLs, got %d", len(urls))
	}
	var count int
	db.QueryRow("SELECT COUNT(*) FROM signing_records WHERE deleted_at IS NULL").Scan(&count)
	if count != 2 {
		t.Errorf("expected 2 signing records, got %d", count)
	}
	files, _ := os.ReadDir(outDir)
	if len(files) != 2 {
		t.Errorf("expected 2 output files, got %d", len(files))
	}
}

func TestSignAndListRecords(t *testing.T) {
	db := setupDB(t)
	db.Exec("INSERT INTO templates (name, bg_image) VALUES ('sign-test', 'test/bg.png')")

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "id", Value: "1"}}
	c.Request = httptest.NewRequest("POST", "/api/templates/1/sign",
		strings.NewReader(`{"fields_data":{"name":"test"},"effect_preset":"light"}`))
	c.Request.Header.Set("Content-Type", "application/json")

	SignHandler(db, t.TempDir(), t.TempDir())(c)

	if w.Code != 500 {
		t.Errorf("expected 500 (missing bg file), got %d: %s", w.Code, w.Body.String())
	}
}

func setupSignTest(t *testing.T) (*sql.DB, string, string) {
	t.Helper()
	db := setupDB(t)
	if _, err := db.Exec("INSERT INTO templates (name, bg_image) VALUES ('sign-test', '1/bg.png')"); err != nil {
		t.Fatal(err)
	}
	bgDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(bgDir, "1"), 0755); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.RGBA{R: 255, G: 255, B: 255, A: 255})
	f, err := os.Create(filepath.Join(bgDir, "1", "bg.png"))
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()
	return db, bgDir, t.TempDir()
}

func invokeSign(db *sql.DB, bgDir, outDir, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "id", Value: "1"}}
	c.Request = httptest.NewRequest("POST", "/api/templates/1/sign", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	SignHandler(db, bgDir, outDir)(c)
	return w
}

func TestDeleteRecord(t *testing.T) {
	db := setupDB(t)
	db.Exec("INSERT INTO templates (name) VALUES ('t')")
	db.Exec("INSERT INTO signing_records (template_id) VALUES (1)")

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "id", Value: "1"}}
	c.Request = httptest.NewRequest("DELETE", "/api/records/1", nil)

	DeleteRecordHandler(db)(c)

	if w.Code != 200 {
		t.Errorf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestAdminStats(t *testing.T) {
	db := setupDB(t)
	db.Exec("INSERT INTO templates (name) VALUES ('t')")
	db.Exec("INSERT INTO signing_records (template_id) VALUES (1)")
	db.Exec("INSERT INTO fonts (filename) VALUES ('f.ttf')")

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/api/admin/stats", nil)

	StatsHandler(db)(c)

	if w.Code != 200 {
		t.Errorf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var res map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &res)
	data := res["data"].(map[string]interface{})
	if data["template_count"].(float64) != 1 {
		t.Errorf("expected 1 template, got %v", data["template_count"])
	}
	if data["record_count"].(float64) != 1 {
		t.Errorf("expected 1 record, got %v", data["record_count"])
	}
	if data["font_count"].(float64) != 1 {
		t.Errorf("expected 1 font, got %v", data["font_count"])
	}
}

func TestImportTemplate(t *testing.T) {
	db := setupDB(t)

	buf := new(bytes.Buffer)
	w := zip.NewWriter(buf)
	f, _ := w.Create("template.json")
	f.Write([]byte(`{"export_version":"1.0","template":{"name":"imported","width":800,"height":1000,"controls":[]}}`))
	w.Close()

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, _ := writer.CreateFormFile("file", "test.zip")
	part.Write(buf.Bytes())
	writer.Close()

	gin.SetMode(gin.TestMode)
	ginW := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(ginW)
	c.Request = httptest.NewRequest("POST", "/api/templates/import", body)
	c.Request.Header.Set("Content-Type", writer.FormDataContentType())

	ImportTemplateHandler(db, t.TempDir())(c)

	if ginW.Code != 200 {
		t.Errorf("expected 200, got %d: %s", ginW.Code, ginW.Body.String())
	}
}

func TestExportTemplate(t *testing.T) {
	db := setupDB(t)
	db.Exec("INSERT INTO templates (name, config_json) VALUES ('exp', '{}')")

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "id", Value: "1"}}
	c.Request = httptest.NewRequest("GET", "/api/templates/1/export", nil)

	ExportTemplateHandler(db, "", "")(c)

	if w.Code != 200 {
		t.Errorf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestExportTemplateNotFound(t *testing.T) {
	db := setupDB(t)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "id", Value: "999"}}
	c.Request = httptest.NewRequest("GET", "/api/templates/999/export", nil)

	ExportTemplateHandler(db, "", "")(c)

	if w.Code != 404 {
		t.Errorf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
}

// --- Font handler tests ---

func decodePage(t *testing.T, body []byte) map[string]interface{} {
	t.Helper()
	var res map[string]interface{}
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	data, ok := res["data"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected page envelope, got %v", res["data"])
	}
	return data
}

func TestListFontsEmpty(t *testing.T) {
	db := setupDB(t)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/api/fonts", nil)

	ListFontsHandler(db)(c)

	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	data := decodePage(t, w.Body.Bytes())
	items := data["items"].([]interface{})
	if len(items) != 0 {
		t.Errorf("expected 0 fonts, got %d", len(items))
	}
	if data["total"].(float64) != 0 {
		t.Errorf("expected total 0, got %v", data["total"])
	}
}

func TestListFontsWithData(t *testing.T) {
	db := setupDB(t)
	db.Exec("INSERT INTO fonts (filename, display_name, original_filename) VALUES ('a.ttf', 'Font A', 'a.ttf')")
	db.Exec("INSERT INTO fonts (filename, display_name, original_filename) VALUES ('b.ttf', 'Font B', 'b.ttf')")

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/api/fonts", nil)

	ListFontsHandler(db)(c)

	data := decodePage(t, w.Body.Bytes())
	items := data["items"].([]interface{})
	if len(items) != 2 {
		t.Errorf("expected 2 fonts, got %d", len(items))
	}
	if data["total"].(float64) != 2 {
		t.Errorf("expected total 2, got %v", data["total"])
	}
}

func TestListFontsPaginates(t *testing.T) {
	db := setupDB(t)
	for _, name := range []string{"f1.ttf", "f2.ttf", "f3.ttf", "f4.ttf", "f5.ttf"} {
		db.Exec("INSERT INTO fonts (filename, display_name, original_filename) VALUES (?, ?, ?)", name, name, name)
	}

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/api/fonts?page=2&page_size=2", nil)

	ListFontsHandler(db)(c)

	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	data := decodePage(t, w.Body.Bytes())
	items := data["items"].([]interface{})
	if len(items) != 2 {
		t.Fatalf("expected 2 fonts on page 2, got %d", len(items))
	}
	if data["total"].(float64) != 5 {
		t.Errorf("expected total 5, got %v", data["total"])
	}
	if data["page"].(float64) != 2 || data["page_size"].(float64) != 2 {
		t.Errorf("expected page 2 / size 2, got %v / %v", data["page"], data["page_size"])
	}

	seen := map[string]bool{}
	for _, raw := range items {
		item := raw.(map[string]interface{})
		seen[item["filename"].(string)] = true
	}
	if !seen["f2.ttf"] || !seen["f3.ttf"] {
		t.Errorf("expected the next two fonts on page 2, got %v", seen)
	}
}

func TestListFontsRejectsOutOfRangePageSize(t *testing.T) {
	db := setupDB(t)
	db.Exec("INSERT INTO fonts (filename) VALUES ('a.ttf')")

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/api/fonts?page=-3&page_size=999", nil)

	ListFontsHandler(db)(c)

	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	data := decodePage(t, w.Body.Bytes())
	if data["page"].(float64) != 1 {
		t.Errorf("expected page to clamp to 1, got %v", data["page"])
	}
	if data["page_size"].(float64) != 20 {
		t.Errorf("expected page_size to fall back to 20, got %v", data["page_size"])
	}
}

func TestListFontsExcludesDeleted(t *testing.T) {
	db := setupDB(t)
	db.Exec("INSERT INTO fonts (filename, deleted_at) VALUES ('active.ttf', NULL)")
	db.Exec("INSERT INTO fonts (filename, deleted_at) VALUES ('deleted.ttf', CURRENT_TIMESTAMP)")

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/api/fonts", nil)

	ListFontsHandler(db)(c)

	data := decodePage(t, w.Body.Bytes())
	items := data["items"].([]interface{})
	if len(items) != 1 {
		t.Errorf("expected 1 active font, got %d", len(items))
	}
	if data["total"].(float64) != 1 {
		t.Errorf("expected total 1, got %v", data["total"])
	}
}

func TestUpdateFontDisplay(t *testing.T) {
	db := setupDB(t)
	db.Exec("INSERT INTO fonts (filename, display_name) VALUES ('f.ttf', 'Old Name')")

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "id", Value: "1"}}
	c.Request = httptest.NewRequest("PUT", "/api/fonts/1",
		strings.NewReader(`{"display_name":"New Name"}`))
	c.Request.Header.Set("Content-Type", "application/json")

	UpdateFontHandler(db)(c)

	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var name string
	db.QueryRow("SELECT display_name FROM fonts WHERE id=1").Scan(&name)
	if name != "New Name" {
		t.Errorf("expected 'New Name', got '%s'", name)
	}
}

func TestUpdateFontNotFound(t *testing.T) {
	db := setupDB(t)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "id", Value: "999"}}
	c.Request = httptest.NewRequest("PUT", "/api/fonts/999",
		strings.NewReader(`{"display_name":"X"}`))
	c.Request.Header.Set("Content-Type", "application/json")

	UpdateFontHandler(db)(c)

	if w.Code != 404 {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

func TestDeleteFont(t *testing.T) {
	db := setupDB(t)
	db.Exec("INSERT INTO fonts (filename) VALUES ('del.ttf')")

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "id", Value: "1"}}
	c.Request = httptest.NewRequest("DELETE", "/api/fonts/1", nil)

	DeleteFontHandler(db)(c)

	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var deleted string
	db.QueryRow("SELECT deleted_at FROM fonts WHERE id=1").Scan(&deleted)
	if deleted == "" {
		t.Error("expected deleted_at to be set")
	}
}

func TestDeleteFontNotFound(t *testing.T) {
	db := setupDB(t)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "id", Value: "999"}}
	c.Request = httptest.NewRequest("DELETE", "/api/fonts/999", nil)

	DeleteFontHandler(db)(c)

	if w.Code != 404 {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

// --- Settings handwriting tests ---

func TestGetHandwritingSettingsDefault(t *testing.T) {
	db := setupDB(t)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/api/settings/handwriting", nil)

	GetHandwritingSettings(db)(c)

	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var hw models.HandwritingConfig
	var res map[string]json.RawMessage
	json.Unmarshal(w.Body.Bytes(), &res)
	json.Unmarshal(res["data"], &hw)
	if hw.FontFamily == nil || *hw.FontFamily != "sans-serif" {
		t.Errorf("expected default font_family sans-serif")
	}
	if hw.PaperOpacity == nil || *hw.PaperOpacity != 0.12 {
		t.Errorf("expected default paper_opacity 0.12")
	}
}

func TestUpdateAndGetHandwritingSettings(t *testing.T) {
	db := setupDB(t)

	body := `{"font_family":"TestFont","paper_opacity":0.5,"char_jitter":3.0}`
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("PUT", "/api/settings/handwriting",
		strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	UpdateHandwritingSettings(db)(c)

	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	// Read back
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Request = httptest.NewRequest("GET", "/api/settings/handwriting", nil)

	GetHandwritingSettings(db)(c2)

	var hw2 models.HandwritingConfig
	var res map[string]json.RawMessage
	json.Unmarshal(w2.Body.Bytes(), &res)
	json.Unmarshal(res["data"], &hw2)
	if hw2.FontFamily == nil || *hw2.FontFamily != "TestFont" {
		t.Errorf("expected font_family 'TestFont', got %v", hw2.FontFamily)
	}
	if hw2.PaperOpacity == nil || *hw2.PaperOpacity != 0.5 {
		t.Errorf("expected paper_opacity 0.5, got %v", hw2.PaperOpacity)
	}
}

func TestUpdateHandwritingSettingsOverwrite(t *testing.T) {
	db := setupDB(t)

	// First write
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("PUT", "/api/settings/handwriting",
		strings.NewReader(`{"font_family":"v1"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	UpdateHandwritingSettings(db)(c)

	// Overwrite
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Request = httptest.NewRequest("PUT", "/api/settings/handwriting",
		strings.NewReader(`{"font_family":"v2"}`))
	c2.Request.Header.Set("Content-Type", "application/json")
	UpdateHandwritingSettings(db)(c2)

	// Verify only one row exists
	var count int
	db.QueryRow("SELECT COUNT(*) FROM settings WHERE key='handwriting'").Scan(&count)
	if count != 1 {
		t.Errorf("expected 1 settings row, got %d", count)
	}
}

// --- Template with handwriting font_family tests ---

func TestCreateTemplateWithHandwritingFontFamily(t *testing.T) {
	db := setupDB(t)

	body := `{"name":"FontTest","handwriting":{"font_family":"CustomFont","paper_opacity":0.9}}`
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/api/templates", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	CreateTemplateHandler(db)(c)

	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	// Verify handwriting row has font_family
	var fontFamily string
	db.QueryRow("SELECT font_family FROM template_handwriting WHERE template_id=1").Scan(&fontFamily)
	if fontFamily != "CustomFont" {
		t.Errorf("expected font_family 'CustomFont', got '%s'", fontFamily)
	}
}

func TestUpdateTemplateHandwritingFontFamily(t *testing.T) {
	db := setupDB(t)
	db.Exec("INSERT INTO templates (name) VALUES ('t')")

	body := `{"name":"t","controls":[],"handwriting":{"font_family":"UpdatedFont","char_jitter":5.0}}`
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "id", Value: "1"}}
	c.Request = httptest.NewRequest("PUT", "/api/templates/1", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	UpdateTemplateHandler(db)(c)

	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	// Verify
	var fontFamily string
	db.QueryRow("SELECT font_family FROM template_handwriting WHERE template_id=1").Scan(&fontFamily)
	if fontFamily != "UpdatedFont" {
		t.Errorf("expected font_family 'UpdatedFont', got '%s'", fontFamily)
	}
}

func TestGetTemplateHandwritingFontFamily(t *testing.T) {
	db := setupDB(t)
	db.Exec("INSERT INTO templates (name) VALUES ('t')")
	db.Exec(`INSERT INTO template_handwriting (template_id, font_family, paper_opacity)
		VALUES (1, 'FromDB', 0.33)`)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "id", Value: "1"}}
	c.Request = httptest.NewRequest("GET", "/api/templates/1", nil)

	GetTemplateHandler(db)(c)

	var res map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &res)
	hw := res["data"].(map[string]interface{})["handwriting"].(map[string]interface{})
	if hw["font_family"] != "FromDB" {
		t.Errorf("expected font_family 'FromDB', got %v", hw["font_family"])
	}
	if hw["paper_opacity"] != 0.33 {
		t.Errorf("expected paper_opacity 0.33, got %v", hw["paper_opacity"])
	}
}

// --- HandwritingConfig.Merge model tests ---

func TestHandwritingConfigMergeFontFamilyOverride(t *testing.T) {
	base := models.DefaultHandwriting()
	other := models.HandwritingConfig{FontFamily: models.SP("OverrideFont")}
	merged := base.Merge(other)
	if *merged.FontFamily != "OverrideFont" {
		t.Errorf("expected 'OverrideFont', got '%s'", *merged.FontFamily)
	}
	// Other fields unchanged
	if *merged.PaperOpacity != 0.12 {
		t.Errorf("expected paper_opacity 0.12 preserved, got %v", *merged.PaperOpacity)
	}
}

func TestHandwritingConfigMergePartialOverride(t *testing.T) {
	base := models.DefaultHandwriting()
	// Only override PaperOpacity, leave everything else as default
	other := models.HandwritingConfig{PaperOpacity: models.FP(0.99)}
	merged := base.Merge(other)

	if *merged.PaperOpacity != 0.99 {
		t.Errorf("expected 0.99, got %v", *merged.PaperOpacity)
	}
	if *merged.CharJitter != 2.0 {
		t.Errorf("expected char_jitter 2.0 preserved, got %v", *merged.CharJitter)
	}
	if *merged.FontFamily != "sans-serif" {
		t.Errorf("expected font_family 'sans-serif' preserved, got '%s'", *merged.FontFamily)
	}
}

func TestHandwritingConfigMergeThreeLevelCascade(t *testing.T) {
	// Simulate: defaults → global → template → sign
	defaults := models.DefaultHandwriting()

	// Global overrides font_family only
	global := models.HandwritingConfig{FontFamily: models.SP("GlobalFont")}
	afterGlobal := defaults.Merge(global)

	// Template overrides char_jitter only (font_family comes from global)
	tmpl := models.HandwritingConfig{CharJitter: models.FP(5.0)}
	afterTemplate := afterGlobal.Merge(tmpl)

	// Sign overrides paper_opacity only
	sign := models.HandwritingConfig{PaperOpacity: models.FP(0.99)}
	final := afterTemplate.Merge(sign)

	// Verify all three overrides are present
	if *final.FontFamily != "GlobalFont" {
		t.Errorf("expected font_family 'GlobalFont', got '%s'", *final.FontFamily)
	}
	if *final.CharJitter != 5.0 {
		t.Errorf("expected char_jitter 5.0, got %v", *final.CharJitter)
	}
	if *final.PaperOpacity != 0.99 {
		t.Errorf("expected paper_opacity 0.99, got %v", *final.PaperOpacity)
	}
	// Fields not overridden should remain defaults
	if *final.InkSpotsMax != 2 {
		t.Errorf("expected ink_spots_max 2 (default), got %v", *final.InkSpotsMax)
	}
}

func TestHandwritingConfigMergeEmptyOther(t *testing.T) {
	base := models.DefaultHandwriting()
	other := models.HandwritingConfig{}
	merged := base.Merge(other)

	// All fields should remain as base
	if *merged.FontFamily != "sans-serif" {
		t.Errorf("expected 'sans-serif', got '%s'", *merged.FontFamily)
	}
	if *merged.PaperOpacity != 0.12 {
		t.Errorf("expected 0.12, got %v", *merged.PaperOpacity)
	}
}

func multipartRequest(t *testing.T, field string, files map[string][]byte) *http.Request {
	t.Helper()
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	for name, content := range files {
		part, err := writer.CreateFormFile(field, name)
		if err != nil {
			t.Fatal(err)
		}
		part.Write(content)
	}
	writer.Close()
	req := httptest.NewRequest("POST", "/api/fonts/batch", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	return req
}

func fontBatchDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "inkflow_fonts_*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func setBatchLimit(t *testing.T, db *sql.DB, limit int) {
	t.Helper()
	if _, err := db.Exec("INSERT INTO settings (key, value) VALUES ('font_batch_limit', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value", strconv.Itoa(limit)); err != nil {
		t.Fatal(err)
	}
}

func TestCreateFontsBatchUploadsMultiple(t *testing.T) {
	db := setupDB(t)
	dir := fontBatchDir(t)

	req := multipartRequest(t, "files", map[string][]byte{
		"alpha.ttf":  []byte("font-data-alpha"),
		"beta.woff2": []byte("font-data-beta"),
	})
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = req

	CreateFontsBatchHandler(db, dir)(c)

	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var res struct {
		Data struct {
			Uploaded   []fontBatchItem `json:"uploaded"`
			Duplicates []fontBatchItem `json:"duplicates"`
			Failed     []fontBatchItem `json:"failed"`
		} `json:"data"`
	}
	json.Unmarshal(w.Body.Bytes(), &res)
	if len(res.Data.Uploaded) != 2 {
		t.Errorf("expected 2 uploaded, got %d", len(res.Data.Uploaded))
	}
	if len(res.Data.Duplicates) != 0 || len(res.Data.Failed) != 0 {
		t.Errorf("expected no duplicates/failed, got dup=%d fail=%d", len(res.Data.Duplicates), len(res.Data.Failed))
	}
	var count int
	db.QueryRow("SELECT COUNT(*) FROM fonts WHERE deleted_at IS NULL").Scan(&count)
	if count != 2 {
		t.Errorf("expected 2 rows in db, got %d", count)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Errorf("expected 2 files on disk, got %d", len(entries))
	}
}

func TestCreateFontsBatchDuplicate(t *testing.T) {
	db := setupDB(t)
	dir := fontBatchDir(t)

	req := multipartRequest(t, "files", map[string][]byte{
		"one.ttf": []byte("same-content"),
		"two.ttf": []byte("same-content"),
	})
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = req

	CreateFontsBatchHandler(db, dir)(c)

	var res struct {
		Data struct {
			Uploaded   []fontBatchItem `json:"uploaded"`
			Duplicates []fontBatchItem `json:"duplicates"`
			Failed     []fontBatchItem `json:"failed"`
		} `json:"data"`
	}
	json.Unmarshal(w.Body.Bytes(), &res)
	if len(res.Data.Uploaded) != 1 {
		t.Errorf("expected 1 uploaded, got %d", len(res.Data.Uploaded))
	}
	if len(res.Data.Duplicates) != 1 {
		t.Errorf("expected 1 duplicate, got %d", len(res.Data.Duplicates))
	}
	name := res.Data.Duplicates[0].OriginalFilename
	if name != "one.ttf" && name != "two.ttf" {
		t.Errorf("expected duplicate one of one.ttf/two.ttf, got '%s'", name)
	}
}

func TestCreateFontsBatchInvalidExt(t *testing.T) {
	db := setupDB(t)
	dir := fontBatchDir(t)

	req := multipartRequest(t, "files", map[string][]byte{
		"ok.ttf":  []byte("good-font"),
		"bad.txt": []byte("not a font"),
	})
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = req

	CreateFontsBatchHandler(db, dir)(c)

	var res struct {
		Data struct {
			Uploaded   []fontBatchItem `json:"uploaded"`
			Duplicates []fontBatchItem `json:"duplicates"`
			Failed     []fontBatchItem `json:"failed"`
		} `json:"data"`
	}
	json.Unmarshal(w.Body.Bytes(), &res)
	if len(res.Data.Uploaded) != 1 {
		t.Errorf("expected 1 uploaded, got %d", len(res.Data.Uploaded))
	}
	if len(res.Data.Failed) != 1 {
		t.Errorf("expected 1 failed, got %d", len(res.Data.Failed))
	}
	if res.Data.Failed[0].OriginalFilename != "bad.txt" || res.Data.Failed[0].Reason != "文件格式不支持" {
		t.Errorf("unexpected failed item: %+v", res.Data.Failed[0])
	}
}

func TestCreateFontsBatchOverLimitRejectsAll(t *testing.T) {
	db := setupDB(t)
	dir := fontBatchDir(t)
	setBatchLimit(t, db, 1)

	req := multipartRequest(t, "files", map[string][]byte{
		"a.ttf": []byte("aaa"),
		"b.ttf": []byte("bbb"),
	})
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = req

	CreateFontsBatchHandler(db, dir)(c)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
	var count int
	db.QueryRow("SELECT COUNT(*) FROM fonts WHERE deleted_at IS NULL").Scan(&count)
	if count != 0 {
		t.Errorf("expected 0 rows after rejection, got %d", count)
	}
}

func TestCreateFontsBatchUnlimitedWhenZero(t *testing.T) {
	db := setupDB(t)
	dir := fontBatchDir(t)
	setBatchLimit(t, db, 0)

	req := multipartRequest(t, "files", map[string][]byte{
		"a.ttf": []byte("aaa"),
		"b.ttf": []byte("bbb"),
		"c.ttf": []byte("ccc"),
	})
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = req

	CreateFontsBatchHandler(db, dir)(c)

	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var res map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &res)
	uploaded := res["data"].(map[string]interface{})["uploaded"].([]interface{})
	if len(uploaded) != 3 {
		t.Errorf("expected 3 uploaded with unlimited, got %d", len(uploaded))
	}
}

func TestFontBatchLimitDefault(t *testing.T) {
	db := setupDB(t)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/api/settings/font_batch_limit", nil)

	GetFontBatchLimit(db)(c)

	var res struct {
		Data struct {
			Limit int `json:"limit"`
		} `json:"data"`
	}
	json.Unmarshal(w.Body.Bytes(), &res)
	if res.Data.Limit != 10 {
		t.Errorf("expected default limit 10, got %d", res.Data.Limit)
	}
}

func TestFontBatchLimitUpdateAndRead(t *testing.T) {
	db := setupDB(t)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("PUT", "/api/settings/font_batch_limit",
		strings.NewReader(`{"limit":25}`))
	c.Request.Header.Set("Content-Type", "application/json")

	UpdateFontBatchLimit(db)(c)

	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var value string
	db.QueryRow("SELECT value FROM settings WHERE key = 'font_batch_limit'").Scan(&value)
	if value != "25" {
		t.Errorf("expected stored value '25', got '%s'", value)
	}
	if got := readFontBatchLimit(db); got != 25 {
		t.Errorf("expected readFontBatchLimit 25, got %d", got)
	}
}

func TestFontBatchLimitRejectNegative(t *testing.T) {
	db := setupDB(t)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("PUT", "/api/settings/font_batch_limit",
		strings.NewReader(`{"limit":-3}`))
	c.Request.Header.Set("Content-Type", "application/json")

	UpdateFontBatchLimit(db)(c)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func setupMultiPageTemplateTest(t *testing.T) (*sql.DB, string) {
	t.Helper()
	db := setupDB(t)
	bgDir := t.TempDir()
	if _, err := db.Exec("INSERT INTO templates (name, bg_image, width, height) VALUES ('multi', '', 800, 1000)"); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		rel := fmt.Sprintf("1/pages/page_%d.png", i)
		if _, err := db.Exec(`INSERT INTO template_pages (id, template_id, page_index, name, bg_image, width, height)
			VALUES (?, 1, ?, ?, ?, 800, 1000)`, i, i-1, fmt.Sprintf("第 %d 页", i), rel); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(bgDir, "1", "pages")
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		img := image.NewRGBA(image.Rect(0, 0, 4, 4))
		img.Set(0, 0, color.RGBA{R: 255, G: 255, B: 255, A: 255})
		f, err := os.Create(filepath.Join(dir, fmt.Sprintf("page_%d.png", i)))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			f.Close()
			t.Fatal(err)
		}
		f.Close()
	}
	return db, bgDir
}

func TestUpdateAndGetMultiPageTemplate(t *testing.T) {
	db := setupDB(t)
	db.Exec("INSERT INTO templates (name) VALUES ('multi')")
	db.Exec("INSERT INTO template_pages (id, template_id, page_index, name, bg_image, width, height) VALUES (1, 1, 0, '第 1 页', '1/p1.png', 800, 1000)")
	db.Exec("INSERT INTO template_pages (id, template_id, page_index, name, bg_image, width, height) VALUES (2, 1, 1, '第 2 页', '1/p2.png', 900, 1200)")

	body := `{
		"name":"多页模板",
		"pages":[
			{"id":1,"page_index":0,"name":"首页","bg_image":"1/p1.png","width":800,"height":1000},
			{"id":2,"page_index":1,"name":"附页","bg_image":"1/p2.png","width":900,"height":1200}
		],
		"controls":[
			{"id":"c1","label":"姓名","type":"textbox","page_id":1,"x":10,"y":20,"width":100,"height":30},
			{"id":"c2","label":"同意","type":"checkbox","page_id":2,"x":30,"y":40,"width":20,"height":20}
		],
		"rules":[]
	}`
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "id", Value: "1"}}
	c.Request = httptest.NewRequest("PUT", "/api/templates/1", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	UpdateTemplateHandler(db)(c)
	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Params = gin.Params{{Key: "id", Value: "1"}}
	c2.Request = httptest.NewRequest("GET", "/api/templates/1", nil)
	GetTemplateHandler(db)(c2)
	if w2.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w2.Code, w2.Body.String())
	}
	var res struct {
		Data struct {
			Name     string                `json:"name"`
			BgImage  string                `json:"bg_image"`
			Width    int                   `json:"width"`
			Height   int                   `json:"height"`
			Pages    []models.TemplatePage `json:"pages"`
			Controls []models.Control      `json:"controls"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w2.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Data.Pages) != 2 {
		t.Fatalf("expected 2 pages, got %d", len(res.Data.Pages))
	}
	if res.Data.Pages[0].Name != "首页" || res.Data.Pages[1].Name != "附页" {
		t.Errorf("unexpected page names: %+v", res.Data.Pages)
	}
	if res.Data.BgImage != "1/p1.png" || res.Data.Width != 800 || res.Data.Height != 1000 {
		t.Errorf("legacy fields not synced to first page: %+v", res.Data)
	}
	if len(res.Data.Controls) != 2 {
		t.Fatalf("expected 2 controls, got %d", len(res.Data.Controls))
	}
	gotPages := map[string]int64{}
	for _, ctl := range res.Data.Controls {
		gotPages[ctl.ID] = ctl.PageID
	}
	if gotPages["c1"] != 1 || gotPages["c2"] != 2 {
		t.Errorf("unexpected control page ids: %v", gotPages)
	}
}

func TestListTemplatesIncludesPageCount(t *testing.T) {
	db, _ := setupMultiPageTemplateTest(t)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/api/templates", nil)
	ListTemplatesHandler(db)(c)
	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	data := decodePage(t, w.Body.Bytes())
	items := data["items"].([]interface{})
	if len(items) != 1 {
		t.Fatalf("expected 1 template, got %d", len(items))
	}
	if got := items[0].(map[string]interface{})["page_count"].(float64); got != 2 {
		t.Errorf("expected page_count 2, got %v", got)
	}
}

func TestSignMultiPageCreatesImagePerPage(t *testing.T) {
	db, bgDir := setupMultiPageTemplateTest(t)
	outDir := t.TempDir()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(1, 1, color.RGBA{R: 0, G: 0, B: 0, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	body, _ := json.Marshal(map[string]interface{}{
		"fields_data":      map[string]interface{}{"name": "multi"},
		"page_text_layers": map[string]string{"1": dataURL, "2": dataURL},
	})
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "id", Value: "1"}}
	c.Request = httptest.NewRequest("POST", "/api/templates/1/sign", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	SignHandler(db, bgDir, outDir)(c)
	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var res struct {
		Data struct {
			RecordID  int64    `json:"record_id"`
			ImageURL  string   `json:"image_url"`
			ImageURLs []string `json:"image_urls"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Data.ImageURLs) != 2 {
		t.Fatalf("expected 2 image_urls, got %v", res.Data.ImageURLs)
	}
	if res.Data.ImageURL != res.Data.ImageURLs[0] {
		t.Errorf("image_url should equal first image_urls item")
	}
	for _, u := range res.Data.ImageURLs {
		name := strings.TrimPrefix(u, "/static/output/")
		if _, err := os.Stat(filepath.Join(outDir, name)); err != nil {
			t.Errorf("expected output file %s: %v", name, err)
		}
	}
	var stored string
	db.QueryRow("SELECT image_urls FROM signing_records WHERE id=?", res.Data.RecordID).Scan(&stored)
	var storedURLs []string
	if err := json.Unmarshal([]byte(stored), &storedURLs); err != nil || len(storedURLs) != 2 {
		t.Errorf("expected stored image_urls length 2, got %q (%v)", stored, err)
	}

	// Record API returns image_urls
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Request = httptest.NewRequest("GET", "/api/records", nil)
	ListRecordsHandler(db)(c2)
	data := decodePage(t, w2.Body.Bytes())
	items := data["items"].([]interface{})
	if len(items) != 1 {
		t.Fatalf("expected 1 record, got %d", len(items))
	}
	if got := len(items[0].(map[string]interface{})["image_urls"].([]interface{})); got != 2 {
		t.Errorf("expected record image_urls length 2, got %d", got)
	}
}

func TestSignSaveOnlyStoresFieldsWithoutGeneratingImages(t *testing.T) {
	db, bgDir := setupMultiPageTemplateTest(t)
	outDir := t.TempDir()

	post := func(payload map[string]interface{}) (int, struct {
		Data struct {
			RecordID  int64    `json:"record_id"`
			ImageURL  string   `json:"image_url"`
			ImageURLs []string `json:"image_urls"`
		} `json:"data"`
	}) {
		body, _ := json.Marshal(payload)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Params = gin.Params{{Key: "id", Value: "1"}}
		c.Request = httptest.NewRequest("POST", "/api/templates/1/sign", bytes.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		SignHandler(db, bgDir, outDir)(c)
		var res struct {
			Data struct {
				RecordID  int64    `json:"record_id"`
				ImageURL  string   `json:"image_url"`
				ImageURLs []string `json:"image_urls"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatalf("decode response: %v (%s)", err, w.Body.String())
		}
		return w.Code, res
	}

	code, res := post(map[string]interface{}{
		"fields_data": map[string]interface{}{"name": "draft"},
		"save_only":   true,
	})
	if code != 200 {
		t.Fatalf("expected 200, got %d", code)
	}
	if res.Data.RecordID <= 0 {
		t.Fatalf("expected record id, got %d", res.Data.RecordID)
	}
	if res.Data.ImageURL != "" || len(res.Data.ImageURLs) != 0 {
		t.Fatalf("save_only should not generate images, got %+v", res.Data)
	}
	entries, err := os.ReadDir(outDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("save_only should not write output files, got %d", len(entries))
	}

	var storedFields string
	if err := db.QueryRow("SELECT fields_data FROM signing_records WHERE id = ?", res.Data.RecordID).Scan(&storedFields); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(storedFields, `"draft"`) {
		t.Errorf("expected saved draft fields, got %s", storedFields)
	}

	// Updating through record_id reuses the same record and keeps fields fresh.
	code, updated := post(map[string]interface{}{
		"fields_data": map[string]interface{}{"name": "final"},
		"record_id":   res.Data.RecordID,
		"save_only":   true,
	})
	if code != 200 || updated.Data.RecordID != res.Data.RecordID {
		t.Fatalf("expected update to reuse record %d, got code=%d id=%d", res.Data.RecordID, code, updated.Data.RecordID)
	}
	if err := db.QueryRow("SELECT fields_data FROM signing_records WHERE id = ?", res.Data.RecordID).Scan(&storedFields); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(storedFields, `"final"`) {
		t.Errorf("expected updated fields, got %s", storedFields)
	}

	// Generating images afterwards updates the same record instead of creating a new one.
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	code, signed := post(map[string]interface{}{
		"fields_data":      map[string]interface{}{"name": "final"},
		"record_id":        res.Data.RecordID,
		"page_text_layers": map[string]string{"1": dataURL, "2": dataURL},
	})
	if code != 200 {
		t.Fatalf("expected 200 signing, got %d", code)
	}
	if signed.Data.RecordID != res.Data.RecordID || len(signed.Data.ImageURLs) != 2 {
		t.Fatalf("expected same record with 2 images, got id=%d urls=%v", signed.Data.RecordID, signed.Data.ImageURLs)
	}
	var count int
	db.QueryRow("SELECT COUNT(*) FROM signing_records WHERE template_id = 1").Scan(&count)
	if count != 1 {
		t.Errorf("expected single record, got %d", count)
	}
}

func TestExportImportMultiPageRoundTrip(t *testing.T) {
	db, bgDir := setupMultiPageTemplateTest(t)
	db.Exec(`INSERT INTO template_controls (id, template_id, page_id, label, type) VALUES ('c1', 1, 1, '姓名', 'textbox')`)
	db.Exec(`INSERT INTO template_controls (id, template_id, page_id, label, type) VALUES ('c2', 1, 2, '同意', 'checkbox')`)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "id", Value: "1"}}
	c.Request = httptest.NewRequest("GET", "/api/templates/1/export", nil)
	ExportTemplateHandler(db, bgDir, "")(c)
	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	zr, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	foundPage2 := false
	var templateJSON []byte
	for _, f := range zr.File {
		if f.Name == "pages/page_2.png" {
			foundPage2 = true
		}
		if f.Name == "template.json" {
			rc, _ := f.Open()
			templateJSON, _ = io.ReadAll(rc)
			rc.Close()
		}
	}
	if !foundPage2 {
		t.Error("expected pages/page_2.png in export zip")
	}
	if !strings.Contains(string(templateJSON), `"export_version": "3.0"`) {
		t.Errorf("expected export_version 3.0, got %s", string(templateJSON))
	}

	db2 := setupDB(t)
	importBody := &bytes.Buffer{}
	writer := multipart.NewWriter(importBody)
	part, _ := writer.CreateFormFile("file", "multi.zip")
	part.Write(w.Body.Bytes())
	writer.Close()
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Request = httptest.NewRequest("POST", "/api/templates/import", importBody)
	c2.Request.Header.Set("Content-Type", writer.FormDataContentType())
	ImportTemplateHandler(db2, t.TempDir())(c2)
	if w2.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w2.Code, w2.Body.String())
	}
	var newID int64
	db2.QueryRow("SELECT id FROM templates WHERE name='multi'").Scan(&newID)

	w3 := httptest.NewRecorder()
	c3, _ := gin.CreateTestContext(w3)
	c3.Params = gin.Params{{Key: "id", Value: strconv.FormatInt(newID, 10)}}
	c3.Request = httptest.NewRequest("GET", "/api/templates/"+strconv.FormatInt(newID, 10), nil)
	GetTemplateHandler(db2)(c3)
	if w3.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w3.Code, w3.Body.String())
	}
	var got struct {
		Data struct {
			Pages    []models.TemplatePage `json:"pages"`
			Controls []models.Control      `json:"controls"`
		} `json:"data"`
	}
	json.Unmarshal(w3.Body.Bytes(), &got)
	if len(got.Data.Pages) != 2 {
		t.Fatalf("expected 2 imported pages, got %d", len(got.Data.Pages))
	}
	pageIDs := map[int64]bool{}
	for _, p := range got.Data.Pages {
		pageIDs[p.ID] = true
	}
	if got.Data.Pages[0].Width != 800 || got.Data.Pages[1].BgImage == "" {
		t.Errorf("unexpected imported page data: %+v", got.Data.Pages)
	}
	for _, ctl := range got.Data.Controls {
		if !pageIDs[ctl.PageID] {
			t.Errorf("control %s has page_id %d not in pages", ctl.ID, ctl.PageID)
		}
	}
}

func TestUpdateTemplatePersistsControlsAndRulesInOrder(t *testing.T) {
	db := setupDB(t)
	db.Exec("INSERT INTO templates (name) VALUES ('t')")
	body := `{
		"name":"t",
		"controls":[
			{"id":"c1","label":"A","type":"textbox","x":1,"y":2,"width":100,"height":30,"required":true},
			{"id":"c2","label":"B","type":"checkbox","x":3,"y":4,"width":20,"height":20}
		],
		"rules":[
			{"id":"r1","type":"show","name":"show c1","target":"c1","config":{"source":"c2"}},
			{"id":"r2","type":"require","name":"require c2","target":"c2","config":{}}
		]
	}`
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "id", Value: "1"}}
	c.Request = httptest.NewRequest("PUT", "/api/templates/1", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	UpdateTemplateHandler(db)(c)
	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var ctlOrder string
	if err := db.QueryRow("SELECT group_concat(id, ',') FROM (SELECT id FROM template_controls WHERE template_id=1 ORDER BY sort_order)").Scan(&ctlOrder); err != nil {
		t.Fatal(err)
	}
	if ctlOrder != "c1,c2" {
		t.Errorf("unexpected control order: %s", ctlOrder)
	}
	var ruleOrder, config string
	if err := db.QueryRow("SELECT group_concat(id, ',') FROM (SELECT id FROM template_rules WHERE template_id=1 ORDER BY sort_order)").Scan(&ruleOrder); err != nil {
		t.Fatal(err)
	}
	if ruleOrder != "r1,r2" {
		t.Errorf("unexpected rule order: %s", ruleOrder)
	}
	if err := db.QueryRow("SELECT config_json FROM template_rules WHERE id='r1'").Scan(&config); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(config, `"source":"c2"`) {
		t.Errorf("unexpected rule config: %s", config)
	}
}

func TestPaperTextureHandlerReturnsDeterministicPNG(t *testing.T) {
	get := func(query string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", "/api/paper-texture?"+query, nil)
		PaperTextureHandler()(c)
		return w
	}
	w := get("w=64&h=48&v=1")
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Content-Type"); !strings.HasPrefix(got, "image/png") {
		t.Errorf("unexpected content type: %q", got)
	}
	if got := w.Header().Get("Cache-Control"); !strings.Contains(got, "immutable") {
		t.Errorf("unexpected cache-control: %q", got)
	}
	img, err := png.Decode(bytes.NewReader(w.Body.Bytes()))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if img.Bounds().Dx() != 64 || img.Bounds().Dy() != 48 {
		t.Errorf("unexpected bounds: %v", img.Bounds())
	}
	w2 := get("w=64&h=48")
	if !bytes.Equal(w.Body.Bytes(), w2.Body.Bytes()) {
		t.Error("texture response should be deterministic")
	}

	for _, q := range []string{"", "w=0&h=10", "w=abc&h=10", "w=9000&h=10", "w=3000&h=3000"} {
		bad := get(q)
		if bad.Code != http.StatusBadRequest {
			t.Errorf("query %q: expected 400, got %d", q, bad.Code)
		}
	}
}
