package core

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func minimalPDF(t *testing.T) []byte {
	t.Helper()
	objects := [][]byte{
		[]byte("<< /Type /Catalog /Pages 2 0 R >>"),
		[]byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
		[]byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] >>"),
	}
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects))
	for i, body := range objects {
		offsets[i] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n", i+1)
		buf.Write(body)
		buf.WriteString("\nendobj\n")
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n", len(objects)+1)
	buf.WriteString("0000000000 65535 f \n")
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return buf.Bytes()
}

func TestPDFToImagesLazyInitConcurrent(t *testing.T) {
	pdfPath := filepath.Join(t.TempDir(), "sample.pdf")
	if err := os.WriteFile(pdfPath, minimalPDF(t), 0o644); err != nil {
		t.Fatal(err)
	}

	const workers = 4
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	baseDir := t.TempDir()
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			outDir := filepath.Join(baseDir, fmt.Sprintf("out-%d", i))
			if err := os.MkdirAll(outDir, 0o755); err != nil {
				errs <- err
				return
			}
			images, err := PDFToImages(pdfPath, outDir)
			if err != nil {
				errs <- err
				return
			}
			if len(images) != 1 {
				errs <- fmt.Errorf("expected 1 image, got %d", len(images))
				return
			}
			if _, err := os.Stat(images[0]); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent PDFToImages failed: %v", err)
	}
}

func multiPagePDF(t *testing.T, pages int) []byte {
	t.Helper()
	kids := make([]string, pages)
	for i := range kids {
		kids[i] = fmt.Sprintf("%d 0 R", i+3)
	}
	objects := [][]byte{
		[]byte("<< /Type /Catalog /Pages 2 0 R >>"),
		[]byte(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), pages)),
	}
	for i := 0; i < pages; i++ {
		objects = append(objects, []byte(fmt.Sprintf(
			"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 120 160] >>")))
	}
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects))
	for i, body := range objects {
		offsets[i] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n", i+1)
		buf.Write(body)
		buf.WriteString("\nendobj\n")
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n", len(objects)+1)
	buf.WriteString("0000000000 65535 f \n")
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return buf.Bytes()
}

func TestPDFToImagesRendersAllPagesInOrder(t *testing.T) {
	const pages = 5
	pdfPath := filepath.Join(t.TempDir(), "multi.pdf")
	if err := os.WriteFile(pdfPath, multiPagePDF(t, pages), 0o644); err != nil {
		t.Fatal(err)
	}
	outDir := t.TempDir()
	images, err := PDFToImages(pdfPath, outDir)
	if err != nil {
		t.Fatalf("PDFToImages: %v", err)
	}
	if len(images) != pages {
		t.Fatalf("expected %d images, got %d", pages, len(images))
	}
	for i, img := range images {
		want := filepath.Join(outDir, fmt.Sprintf("page_%d.png", i+1))
		if img != want {
			t.Errorf("image %d: want %s, got %s", i, want, img)
		}
		info, err := os.Stat(img)
		if err != nil {
			t.Errorf("image %d missing: %v", i, err)
			continue
		}
		if info.Size() == 0 {
			t.Errorf("image %d is empty", i)
		}
	}
}

func TestClosePDFiumAllowsReinitialization(t *testing.T) {
	pdfPath := filepath.Join(t.TempDir(), "sample.pdf")
	if err := os.WriteFile(pdfPath, minimalPDF(t), 0o644); err != nil {
		t.Fatal(err)
	}

	for round := 0; round < 2; round++ {
		outDir := t.TempDir()
		images, err := PDFToImages(pdfPath, outDir)
		if err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		if len(images) != 1 {
			t.Fatalf("round %d: expected 1 image, got %d", round, len(images))
		}
		ClosePDFium()
	}
}
