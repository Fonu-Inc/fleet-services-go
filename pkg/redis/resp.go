package redis

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

func writeCommand(w io.Writer, command string, args ...string) error {
	if _, err := fmt.Fprintf(w, "*%d\r\n$%d\r\n%s\r\n", len(args)+1, len(command), command); err != nil {
		return err
	}
	for _, arg := range args {
		if _, err := fmt.Fprintf(w, "$%d\r\n%s\r\n", len(arg), arg); err != nil {
			return err
		}
	}
	return nil
}

func readReply(reader *bufio.Reader) (any, error) {
	prefix, err := reader.ReadByte()
	if err != nil {
		return nil, err
	}
	line, err := readLine(reader)
	if err != nil {
		return nil, err
	}

	switch prefix {
	case '+':
		return line, nil
	case '-':
		return nil, errors.New(line)
	case ':':
		return strconv.ParseInt(line, 10, 64)
	case '$', '*':
		size, err := strconv.Atoi(line)
		if err != nil || size == -1 {
			return nil, err
		}
		if prefix == '$' {
			buf := make([]byte, size+2)
			if _, err := io.ReadFull(reader, buf); err != nil {
				return nil, err
			}
			return string(buf[:size]), nil
		}
		items := make([]any, size)
		for i := range items {
			if items[i], err = readReply(reader); err != nil {
				return nil, err
			}
		}
		return items, nil
	default:
		return nil, fmt.Errorf("unsupported redis reply prefix %q", prefix)
	}
}

func readLine(reader *bufio.Reader) (string, error) {
	line, err := reader.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"), nil
}
