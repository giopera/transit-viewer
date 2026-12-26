package feeds

import (
	"archive/zip"
	"bufio"
	"compress/gzip"
	"encoding/gob"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ReadFile reads a downloaded feed, whatever its format.
func ReadFile(path string, cfg *Feed, today time.Time) (*Data, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	head := make([]byte, 4)
	if _, err := io.ReadFull(f, head); err != nil {
		return nil, fmt.Errorf("empty file")
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	switch {
	case string(head) == "PK\x03\x04":
		z, err := zip.NewReader(f, st.Size())
		if err != nil {
			return nil, err
		}
		for _, e := range z.File { // some NeTEx resources are zipped XML
			if strings.HasSuffix(strings.ToLower(e.Name), ".xml") {
				r, err := e.Open()
				if err != nil {
					return nil, err
				}
				defer r.Close()
				return ReadNeTEx(bufio.NewReaderSize(r, 1<<20), cfg)
			}
		}
		return ReadGTFS(z, cfg, today)
	case head[0] == 0x1f && head[1] == 0x8b:
		g, err := gzip.NewReader(bufio.NewReaderSize(f, 1<<20))
		if err != nil {
			return nil, err
		}
		return ReadNeTEx(bufio.NewReaderSize(g, 1<<20), cfg)
	case head[0] == '<' || head[0] == 0xef:
		return ReadNeTEx(bufio.NewReaderSize(f, 1<<20), cfg)
	}
	return nil, fmt.Errorf("neither GTFS nor NeTEx (it starts with %q)", head)
}

// The feeds, reduced to what is compared, are kept as files: rebuilding the
// comparison after an OSM edit does not need the timetables again.

func dataPath(dir, id string) string { return filepath.Join(dir, "feeds", id+".gob.gz") }

// Save writes d atomically.
func (d *Data) Save(dir, id string) error {
	path := dataPath(dir, id)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path + ".part")
	if err != nil {
		return err
	}
	z := gzip.NewWriter(f)
	err = gob.NewEncoder(z).Encode(d)
	if e := z.Close(); err == nil {
		err = e
	}
	if e := f.Sync(); err == nil {
		err = e
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(path+".part", path)
}

// Open reads what Save wrote; os.ErrNotExist when the feed was never loaded.
func Open(dir, id string) (*Data, error) {
	f, err := os.Open(dataPath(dir, id))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	z, err := gzip.NewReader(bufio.NewReader(f))
	if err != nil {
		return nil, err
	}
	d := &Data{}
	return d, gob.NewDecoder(z).Decode(d)
}
