package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

type entry struct {
	fname  string
	isSome bool
}

var urls []entry = nil

type task struct {
	url      string
	filename string
	n        int
}

var (
	nav       *bool
	ul        *bool
	div_class *string
)

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Size() > 0
}

func urlToPdf(mainUrl, filename string) error {
	resp, err := http.Get(mainUrl)
	if err != nil {
		return fmt.Errorf("failed to fetch page: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("bad status: %s", resp.Status)
	}

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("failed to read body: %w", err)
	}

	doc, err := goquery.NewDocumentFromReader(strings.NewReader(string(bodyBytes)))
	if err != nil {
		return fmt.Errorf("failed to parse HTML: %w", err)
	}

	baseUrl, err := url.Parse(mainUrl)
	if err != nil {
		return fmt.Errorf("invalid base URL: %w", err)
	}

	var links []string
	currentUrl := ""

	selectors := []string{}
	if *nav {
		selectors = append(selectors, "nav a[href]")
	}
	if *ul {
		selectors = append(selectors, "ul a[href]")
	}
	if *div_class != "" {
		selectors = append(selectors, fmt.Sprintf("div.%s a[href]", *div_class))
	}

	fmt.Printf("%s, %v", selectors, *nav)

	if len(selectors) == 0 {
		return fmt.Errorf("no selectors specified")
	}

	for _, selector := range selectors {
		doc.Find(selector).Each(func(i int, s *goquery.Selection) {
			link, ok := s.Attr("href")
			if !ok {
				return
			}

			linkUrl, err := url.Parse(link)
			if err != nil {
				return
			}
			finalLink := baseUrl.ResolveReference(linkUrl).String()

			finalLink = getUntilLast(finalLink, '#')

			if finalLink != currentUrl {
				links = append(links, finalLink)
				currentUrl = finalLink
			}
		})
	}

	if len(links) == 0 {
		return fmt.Errorf("no links found")
	}

	urls = make([]entry, len(links))

	const numWorkers = 10
	tasks := make(chan task, len(links))
	errs := make(chan error, len(links))

	for w := 0; w < numWorkers; w++ {
		go workerGetToTmp(tasks, errs)
	}

	e:=os.Mkdir("tmp", os.ModePerm)
	if e!=nil{
		log.Printf("%s", e)
	}
	defer os.RemoveAll("tmp")
	for i, link := range links {
		tasks <- task{
			url:      link,
			filename: fmt.Sprintf("tmp/tmp_%d.pdf", i),
			n:        i,
		}
		log.Printf("Added task %d: %s", i, link)
	}
	close(tasks)

	successCount := 0
	for range links {
		if err := <-errs; err != nil {
			log.Printf("Task error: %v", err)
		} else {
			successCount++
		}
	}

	log.Printf("Successfully generated %d PDFs", successCount)

	fnames := make([]string, 0, successCount)
	for _, e := range urls {
		if e.isSome && fileExists(e.fname) {
			fnames = append(fnames, e.fname)
		}
	}

	if len(fnames) == 0 {
		return fmt.Errorf("no PDF files were generated successfully")
	}

	log.Printf("Merging %d files into %s", len(fnames), filename)
	err = api.MergeCreateFile(fnames, filename, false, model.NewDefaultConfiguration())
	if err != nil {
		return fmt.Errorf("merge failed: %w", err)
	}

	log.Printf("Done! Output: %s", filename)
	return nil
}

func workerGetToTmp(tasks <-chan task, errs chan<- error) {
	for t := range tasks {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second*30)

		pdfPath := t.filename

		args := []string{
			"--headless=new",
			"--disable-gpu",
			"--no-sandbox",
			fmt.Sprintf("--print-to-pdf=%s", pdfPath),
			"--print-to-pdf-no-header",
			t.url,
		}

		cmd := exec.CommandContext(ctx, "chromium", args...)

		cmdErr := cmd.Run()

		if cmdErr != nil {
			errs <- fmt.Errorf("failed to generate PDF for %s: %w", t.url, cmdErr)
			cancel()
			continue
		}

		if info, statErr := os.Stat(pdfPath); statErr != nil || info.Size() == 0 {
			errs <- fmt.Errorf("PDF file not created or empty: %s", pdfPath)
			cancel()
			continue
		}

		urls[t.n] = entry{
			fname:  pdfPath,
			isSome: true,
		}

		println(t.filename)
		errs <- nil
		cancel()
	}
}

func getUntilLast(url string, char rune) string {
	ch := byte(char)
	index := len(url)
	for i := index - 1; i >= 0; i-- {
		if url[i] == ch {
			index = i
			break
		}
	}
	return url[:index]
}

func init() {
	nav = flag.Bool( "nav", false, "search in nav tags")
	// *nav = !(*nav)
	ul = flag.Bool( "ul", false, "search in ul tags")
	div_class = flag.String( "div", "", "search in div class tags according to your import")
	flag.Parse()

}

func main() {
	log.SetFlags(log.LstdFlags | log.Lshortfile)

	args := flag.Args()
	fmt.Printf("%s", args)

	if len(args) < 1 {
		println("Usage: htmbooks [flags] <url> [file] , file by default is 'book.pdf'")
		println(
			`flags:
			 -nav, -ul searches in listed tags
			 -div=<tag> will try to search links in provided div class`,
		)
	} else if len(args) == 1 {
		urlToPdf(args[0], "book.pdf")
	} else {
		urlToPdf(args[0], args[1])
	}
}
