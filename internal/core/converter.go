package core

import (
	"context"
	"fmt"
	"image/png"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/webassembly"
)

const pdfRenderMaxWorkers = 4

var (
	pdfiumMu   sync.RWMutex
	pdfiumPool pdfium.Pool
)

func ensurePDFiumPool() (pdfium.Pool, error) {
	pdfiumMu.RLock()
	pool := pdfiumPool
	pdfiumMu.RUnlock()
	if pool != nil {
		return pool, nil
	}

	pdfiumMu.Lock()
	defer pdfiumMu.Unlock()
	if pdfiumPool != nil {
		return pdfiumPool, nil
	}

	pool, err := webassembly.Init(webassembly.Config{
		MinIdle: 1, MaxIdle: 2, MaxTotal: 4,
	})
	if err != nil {
		return nil, fmt.Errorf("pdfium init: %w", err)
	}
	pdfiumPool = pool
	slog.Info("pdfium initialized lazily")
	return pool, nil
}

func ClosePDFium() {
	pdfiumMu.Lock()
	defer pdfiumMu.Unlock()
	if pdfiumPool != nil {
		pdfiumPool.Close()
		pdfiumPool = nil
	}
}

func pdfPageCount(pool pdfium.Pool, data []byte) (int, error) {
	inst, err := pool.GetInstance(30 * time.Second)
	if err != nil {
		return 0, fmt.Errorf("pdfium instance: %w", err)
	}
	defer inst.Close()
	doc, err := inst.OpenDocument(&requests.OpenDocument{File: &data})
	if err != nil {
		return 0, fmt.Errorf("open: %w", err)
	}
	defer inst.FPDF_CloseDocument(
		&requests.FPDF_CloseDocument{Document: doc.Document})
	pageCount, err := inst.FPDF_GetPageCount(
		&requests.FPDF_GetPageCount{Document: doc.Document})
	if err != nil {
		return 0, fmt.Errorf("pagecount: %w", err)
	}
	return pageCount.PageCount, nil
}

// renderPDFWorker renders pages from the shared atomic index until all pages
// are done or a page fails. Each worker uses its own pdfium instance because a
// single instance must not be used concurrently.
func renderPDFWorker(
	pool pdfium.Pool,
	data []byte,
	outDir string,
	pageCount int,
	next *int64,
	outs []string,
	ctx context.Context,
	errOnce *sync.Once,
	firstErr *error,
	cancel context.CancelFunc,
) {
	inst, err := pool.GetInstance(30 * time.Second)
	if err != nil {
		errOnce.Do(func() { *firstErr = fmt.Errorf("pdfium instance: %w", err); cancel() })
		return
	}
	defer inst.Close()
	doc, err := inst.OpenDocument(&requests.OpenDocument{File: &data})
	if err != nil {
		errOnce.Do(func() { *firstErr = fmt.Errorf("open: %w", err); cancel() })
		return
	}
	defer inst.FPDF_CloseDocument(
		&requests.FPDF_CloseDocument{Document: doc.Document})

	for {
		if ctx.Err() != nil {
			return
		}
		idx := int(atomic.AddInt64(next, 1)) - 1
		if idx >= pageCount {
			return
		}
		r, err := inst.RenderPageInDPI(&requests.RenderPageInDPI{
			DPI: 200,
			Page: requests.Page{ByIndex: &requests.PageByIndex{
				Document: doc.Document, Index: idx,
			}},
		})
		if err != nil {
			errOnce.Do(func() { *firstErr = fmt.Errorf("render %d: %w", idx, err); cancel() })
			return
		}
		out := filepath.Join(outDir, fmt.Sprintf("page_%d.png", idx+1))
		f, err := os.Create(out)
		if err != nil {
			errOnce.Do(func() { *firstErr = fmt.Errorf("create %s: %w", out, err); cancel() })
			return
		}
		enc := png.Encoder{CompressionLevel: png.BestSpeed}
		if err := enc.Encode(f, r.Result.Image); err != nil {
			f.Close()
			os.Remove(out)
			errOnce.Do(func() { *firstErr = fmt.Errorf("encode %s: %w", out, err); cancel() })
			return
		}
		if err := f.Close(); err != nil {
			os.Remove(out)
			errOnce.Do(func() { *firstErr = fmt.Errorf("close %s: %w", out, err); cancel() })
			return
		}
		outs[idx] = out
	}
}

func PDFToImages(path string, outDir string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read: %w", err)
	}
	pool, err := ensurePDFiumPool()
	if err != nil {
		return nil, err
	}
	pageCount, err := pdfPageCount(pool, data)
	if err != nil {
		return nil, err
	}
	outs := make([]string, pageCount)
	workers := pageCount
	if workers > pdfRenderMaxWorkers {
		workers = pdfRenderMaxWorkers
	}
	if workers <= 0 {
		return outs, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var next int64
	var wg sync.WaitGroup
	var errOnce sync.Once
	var firstErr error
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			renderPDFWorker(pool, data, outDir, pageCount, &next, outs, ctx, &errOnce, &firstErr, cancel)
		}()
	}
	wg.Wait()
	if firstErr != nil {
		for _, out := range outs {
			if out != "" {
				os.Remove(out)
			}
		}
		return nil, firstErr
	}
	return outs, nil
}
