package main

import (
	"archive/zip"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/Jeffiston/V-Chat/internal/config"
	"github.com/Jeffiston/V-Chat/internal/update"
)

// portable packs a build into a zip that unpacks to one folder:
//
//	V-Chat/vchat.exe
//	V-Chat/vchat.exe.sig       (if the build is signed: keeps network updates working)
//	V-Chat/vchat-portable.txt  (the marker: data is kept in V-Chat/data)
func portable(args []string) error {
	fs := flag.NewFlagSet("portable", flag.ExitOnError)
	out := fs.String("out", "", "zip file to write (default: V-Chat-portable.zip next to the program)")
	folder := fs.String("folder", "V-Chat", "name of the folder inside the zip")
	name := fs.String("name", "", "file name of the program inside the zip (default: its current name)")
	_ = fs.Parse(args)
	if fs.NArg() != 1 {
		usage()
	}
	exe := fs.Arg(0)
	if *out == "" {
		*out = filepath.Join(filepath.Dir(exe), "V-Chat-portable.zip")
	}
	if *name == "" {
		*name = filepath.Base(exe)
	}
	signed, err := checkSig(exe)
	if err != nil {
		return err
	}
	if err := writePortableZip(*out, *folder, *name, exe, signed); err != nil {
		_ = os.Remove(*out)
		return err
	}
	fmt.Printf("wrote %s\n", *out)
	if !signed {
		fmt.Fprintf(os.Stderr, "warning: %s is not signed (no %s): this portable copy will not update itself over the network\n",
			exe, filepath.Base(update.SigPath(exe)))
	}
	return nil
}

// checkSig reports whether exe has a signature file, and fails if the
// signature belongs to another build: shipping a mismatched pair would
// silently turn network updates off.
func checkSig(exe string) (bool, error) {
	b, err := os.ReadFile(update.SigPath(exe))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	m, err := update.ParseManifest(b)
	if err != nil {
		return false, fmt.Errorf("%s: %w", update.SigPath(exe), err)
	}
	hash, size, err := update.HashFile(exe)
	if err != nil {
		return false, err
	}
	if hash != m.SHA256 || size != m.Size {
		return false, fmt.Errorf("%s does not match %s (sign the program again)", update.SigPath(exe), exe)
	}
	return true, nil
}

func writePortableZip(out, folder, name, exe string, signed bool) error {
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	now := time.Now()
	err = func() error {
		if _, err := zw.CreateHeader(&zip.FileHeader{Name: folder + "/", Method: zip.Store, Modified: now}); err != nil {
			return err
		}
		if err := addFile(zw, path.Join(folder, name), exe, 0o755); err != nil {
			return err
		}
		if signed {
			if err := addFile(zw, path.Join(folder, name+".sig"), update.SigPath(exe), 0o644); err != nil {
				return err
			}
		}
		text := config.PortableMarkerText
		if strings.HasSuffix(strings.ToLower(name), ".exe") {
			text = strings.ReplaceAll(text, "\n", "\r\n") // for older Notepad
		}
		h := &zip.FileHeader{Name: path.Join(folder, config.PortableMarker), Method: zip.Deflate, Modified: now}
		h.SetMode(0o644)
		w, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		_, err = io.WriteString(w, text)
		return err
	}()
	if cerr := zw.Close(); err == nil {
		err = cerr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func addFile(zw *zip.Writer, name, src string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	h, err := zip.FileInfoHeader(info)
	if err != nil {
		return err
	}
	h.Name, h.Method = name, zip.Deflate
	h.SetMode(mode)
	w, err := zw.CreateHeader(h)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, in)
	return err
}
