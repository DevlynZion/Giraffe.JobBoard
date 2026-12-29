package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
)

const (
	windows    = "windows"
	maxProgram = 512 << 20
)

func (s *Source) archiveName(v Version) string {
	extension := ".tar.gz"
	if s.OS == windows {
		extension = ".zip"
	}
	return fmt.Sprintf("jobboard_%s_%s_%s%s", v, s.OS, s.Arch, extension)
}

func (s *Source) programIn(name string, archive []byte) (program []byte, err error) {
	if s.OS == windows {
		program, err = fromZip(archive, "jobboard.exe")
	} else {
		program, err = fromTarGz(archive, "jobboard")
	}
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", name, err)
	}
	return program, nil
}

func fromZip(archive []byte, name string) (program []byte, err error) {
	files, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, err
	}
	for _, file := range files.File {
		if file.Name != name || !file.Mode().IsRegular() {
			continue
		}
		body, err := file.Open()
		if err != nil {
			return nil, err
		}
		program, err := readProgram(body)
		return program, errors.Join(err, body.Close())
	}
	return nil, fmt.Errorf("it holds no %s", name)
}

func fromTarGz(archive []byte, name string) ([]byte, error) {
	unpacked, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	files := tar.NewReader(unpacked)
	for {
		header, err := files.Next()
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("it holds no %s", name)
		}
		if err != nil {
			return nil, err
		}
		if header.Name == name && header.Typeflag == tar.TypeReg {
			return readProgram(files)
		}
	}
}

func readProgram(from io.Reader) ([]byte, error) {
	program, err := io.ReadAll(io.LimitReader(from, maxProgram+1))
	switch {
	case err != nil:
		return nil, err
	case len(program) == 0:
		return nil, errors.New("the program in it is empty")
	case len(program) > maxProgram:
		return nil, fmt.Errorf("the program in it is larger than %d bytes", maxProgram)
	}
	return program, nil
}
