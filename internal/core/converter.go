package core

import (
	"fmt"
	"image/png"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/webassembly"
)

var (
	pdfiumMu   sync.RWMutex
	pdfiumPool pdfium.Pool
	pdfiumInst pdfium.Pdfium
)

func ensurePDFium() (pdfium.Pdfium, error) {
	pdfiumMu.RLock()
	inst := pdfiumInst
	pdfiumMu.RUnlock()
	if inst != nil {
		return inst, nil
	}

	pdfiumMu.Lock()
	defer pdfiumMu.Unlock()
	if pdfiumInst != nil {
		return pdfiumInst, nil
	}

	pool, err := webassembly.Init(webassembly.Config{
		MinIdle: 1, MaxIdle: 2, MaxTotal: 4,
	})
	if err != nil {
		return nil, fmt.Errorf("pdfium init: %w", err)
	}
	inst, err = pool.GetInstance(30 * time.Second)
	if err != nil {
		pool.Close()
		return nil, fmt.Errorf("pdfium instance: %w", err)
	}
	pdfiumPool, pdfiumInst = pool, inst
	slog.Info("pdfium initialized lazily")
	return inst, nil
}

func ClosePDFium() {
	pdfiumMu.Lock()
	defer pdfiumMu.Unlock()
	if pdfiumPool != nil {
		pdfiumPool.Close()
		pdfiumPool = nil
		pdfiumInst = nil
	}
}

func PDFToImages(path string, outDir string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read: %w", err)
	}
	inst, err := ensurePDFium()
	if err != nil {
		return nil, err
	}
	doc, err := inst.OpenDocument(&requests.OpenDocument{File: &data})
	if err != nil {
		return nil, fmt.Errorf("open: %w", err)
	}
	defer inst.FPDF_CloseDocument(
		&requests.FPDF_CloseDocument{Document: doc.Document})
	pageCount, err := inst.FPDF_GetPageCount(
		&requests.FPDF_GetPageCount{Document: doc.Document})
	if err != nil {
		return nil, fmt.Errorf("pagecount: %w", err)
	}
	var outs []string
	for i := 0; i < pageCount.PageCount; i++ {
		r, err := inst.RenderPageInDPI(&requests.RenderPageInDPI{
			DPI: 200,
			Page: requests.Page{ByIndex: &requests.PageByIndex{
				Document: doc.Document, Index: i,
			}},
		})
		if err != nil {
			return nil, fmt.Errorf("render %d: %w", i, err)
		}
		out := fmt.Sprintf("%s/page_%d.png", outDir, i+1)
		f, err := os.Create(out)
		if err != nil {
			return nil, fmt.Errorf("create %s: %w", out, err)
		}
		if err := png.Encode(f, r.Result.Image); err != nil {
			f.Close()
			return nil, fmt.Errorf("encode %s: %w", out, err)
		}
		f.Close()
		outs = append(outs, out)
	}
	return outs, nil
}
