package runtime

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
)

// luaFile is the Go state behind a Lua FILE* handle.
type luaFile struct {
	f      *os.File
	std    **os.File     // set on the default handles: f resolves through it
	writer *bufio.Writer // nil when writes must go straight through (stdout/stderr)
	reader *bufio.Reader // lazily created on first read
	closed bool
	self   Value        // the userdata wrapping this handle
	cancel func()       // io.popen: releases the process context
	wait   func() error // io.popen: reaps the child once the stream is closed
}

// ioFile returns the underlying file. The default handles resolve the
// os.Std* variables at I/O time, so a host that swaps os.Stdout keeps
// print and io.write on the same stream.
func (lf *luaFile) ioFile() *os.File {
	if lf.std != nil {
		return *lf.std
	}
	return lf.f
}

// ioState holds an Env's io.input/io.output defaults plus its stderr handle.
// Environments are independent: redirecting io.output in one never affects
// another.
type ioState struct {
	input  *luaFile
	output *luaFile
	stderr *luaFile
}

// ioStateFor returns the Env's io state, building the default handles on
// first use. The state lives on the Env itself, so it dies with it. The
// default output has no bufio writer, so io.write and print (which writes
// os.Stdout directly) keep one interleaving order.
func ioStateFor(e *Env) *ioState {
	if e.io == nil {
		e.io = &ioState{
			input:  ioNewHandleStd(&os.Stdin, false),
			output: ioNewHandleStd(&os.Stdout, false),
			stderr: ioNewHandleStd(&os.Stderr, false),
		}
	}
	return e.io
}

// ioFileMeta is the metatable shared by every file handle: __index holds the
// methods, so file:read resolves through the index table, and __tostring
// names the handle. Built on first use, since the default handles exist
// while the io library itself is being installed.
var (
	ioFileMetaOnce sync.Once
	ioFileMetaTab  *Table
)

func ioFileMeta() *Table {
	ioFileMetaOnce.Do(func() {
		buildFileMeta()
	})
	return ioFileMetaTab
}

func buildFileMeta() {
	methods := NewTable()
	method := func(name string, fn func(_ *Env, lf *luaFile, args []Value) []Value) {
		methods.Set(String(name), NewClosure(func(env *Env, args []Value) []Value {
			lf := ioFileOf(Arg(args, 0))
			if lf == nil {
				if !Arg(args, 0).IsNil() {
					Errorf("bad argument #1 to '%s' (FILE* expected, got %s)", name, Arg(args, 0).Type())
				}
				// Bare call (file.read()): no receiver, so fall back to the
				// matching default stream, like the io.* shortcut does.
				if name == "read" || name == "lines" {
					lf = ioStateFor(env).input
				} else {
					lf = ioStateFor(env).output
				}
			}
			return fn(env, lf, Tail(args, 1))
		}, "file."+name))
	}
	method("close", ioFileClose)
	method("flush", ioFileFlush)
	method("lines", ioFileLines)
	method("read", ioFileRead)
	method("seek", ioFileSeek)
	method("write", ioFileWrite)
	meta := NewTable()
	meta.Set(String("__index"), TableVal(methods))
	meta.Set(String("__tostring"), NewClosure(func(_ *Env, args []Value) []Value {
		lf := ioHandle("tostring", args, 0)
		if lf.closed {
			return []Value{String("file (closed)")}
		}
		return []Value{String(fmt.Sprintf("file (%p)", lf))}
	}, "file.tostring"))
	ioFileMetaTab = meta
}

// ioFileOf unwraps a file-handle userdata, or nil for anything else.
func ioFileOf(v Value) *luaFile {
	if u := v.Userdata(); u != nil {
		if lf, ok := u.Data.(*luaFile); ok {
			return lf
		}
	}
	return nil
}

// ioHandle coerces args[i] into a file handle.
func ioHandle(name string, args []Value, i int) *luaFile {
	v := Arg(args, i)
	if lf := ioFileOf(v); lf != nil {
		return lf
	}
	Errorf("bad argument #%d to '%s' (FILE* expected, got %s)", i+1, name, v.Type())
	return nil
}

// ioNewHandle wraps f: opened files get buffered writes, while the default
// stdout/stderr handles write straight through.
func ioNewHandle(f *os.File, buffered bool) *luaFile {
	lf := &luaFile{f: f}
	if buffered {
		lf.writer = bufio.NewWriter(f)
	}
	u := NewUserdata(lf)
	u.SetMetatable(ioFileMeta())
	lf.self = UserdataVal(u)
	return lf
}

// ioNewHandleStd wraps one of the os.Std* variables: the handle follows the
// variable if a host replaces the stream.
func ioNewHandleStd(f **os.File, buffered bool) *luaFile {
	lf := &luaFile{std: f}
	u := NewUserdata(lf)
	u.SetMetatable(ioFileMeta())
	lf.self = UserdataVal(u)
	return lf
}

// ioUsable raises the standard error on a closed handle.
func (lf *luaFile) ioUsable() {
	if lf.closed {
		ErrorString("attempt to use a closed file")
	}
}

// ioReader returns the handle's buffered reader, creating it on first use.
func (lf *luaFile) ioReader() *bufio.Reader {
	if lf.reader == nil {
		lf.reader = bufio.NewReader(lf.ioFile())
	}
	return lf.reader
}

// ioWriteString writes s through the bufio writer when there is one,
// straight to the file otherwise, raising on failure.
func (lf *luaFile) ioWriteString(s string) {
	if lf.writer != nil {
		if _, err := lf.writer.WriteString(s); err != nil {
			Errorf("%v", err)
		}
		return
	}
	if _, err := lf.ioFile().WriteString(s); err != nil {
		Errorf("%v", err)
	}
}

// ioFlush flushes buffered writes; unbuffered handles are always current.
func (lf *luaFile) ioFlush() error {
	if lf.writer == nil {
		return nil
	}
	return lf.writer.Flush()
}

// ioClose flushes and closes the file; the handle counts as closed only
// when the close succeeded.
func (lf *luaFile) ioClose() error {
	err := lf.ioFlush()
	if cerr := lf.ioFile().Close(); err == nil {
		err = cerr
	}
	lf.reader = nil
	if err == nil {
		lf.closed = true
	}
	return err
}

// ioCheckMode validates an fopen-style mode string (r/w/a, then any number
// of 'b's with at most one '+', so both "r+b" and "rb+" work) and maps it
// to os.OpenFile flags.
func ioCheckMode(mode string) int {
	if mode == "" {
		Errorf("bad argument #2 to 'open' (invalid mode)")
	}
	var flags int
	switch mode[0] {
	case 'r':
		flags = os.O_RDONLY
	case 'w':
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	case 'a':
		flags = os.O_WRONLY | os.O_CREATE | os.O_APPEND
	default:
		Errorf("bad argument #2 to 'open' (invalid mode)")
	}
	plus := false
	for i := 1; i < len(mode); i++ {
		switch mode[i] {
		case 'b':
		case '+':
			if plus {
				Errorf("bad argument #2 to 'open' (invalid mode)")
			}
			plus = true
		default:
			Errorf("bad argument #2 to 'open' (invalid mode)")
		}
	}
	if plus {
		// '+' upgrades the access mode to read-write, keeping truncate and
		// append behavior.
		flags = (flags &^ (os.O_RDONLY | os.O_WRONLY | os.O_RDWR)) | os.O_RDWR
	}
	return flags
}

// ioErrMsg renders a failed open the way Lua reports it: "<path>: <reason>".
func ioErrMsg(err error) string {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return fmt.Sprintf("%s: %s", pe.Path, pe.Err)
	}
	return err.Error()
}

// ioSpaceByte reports c in C's isspace set.
func ioSpaceByte(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\v', '\f', '\r':
		return true
	}
	return false
}

// ioNumberByte reports whether c can appear in a number literal: digits,
// hex digits (which also cover the 'e' of exponents and the a/f of inf and
// nan spellings), the other literal markers, signs, and the dot.
func ioNumberByte(c byte) bool {
	switch {
	case c >= '0' && c <= '9', c >= 'a' && c <= 'f', c >= 'A' && c <= 'F':
		return true
	case c == 'x' || c == 'X' || c == 'p' || c == 'P' ||
		c == 'i' || c == 'n' || c == 't' || c == 'y':
		return true
	case c == '+' || c == '-' || c == '.':
		return true
	}
	return false
}

// ioReadLine reads one line, stripping the trailing \n (and a \r before it)
// unless keep is set; ok=false at end of file.
func (lf *luaFile) ioReadLine(keep bool) (Value, bool) {
	line, err := lf.ioReader().ReadString('\n')
	if line == "" {
		if err == nil || err == io.EOF {
			return Nil, false
		}
		Errorf("%v", err)
	}
	if err != nil && err != io.EOF {
		Errorf("%v", err)
	}
	if !keep {
		line = strings.TrimSuffix(line, "\n")
		line = strings.TrimSuffix(line, "\r")
	}
	return String(line), true
}

// ioReadCount reads exactly k bytes when k > 0 (fewer only at end of file);
// k == 0 asks for a lookahead test: "" unless the file is drained.
func (lf *luaFile) ioReadCount(k int64) (Value, bool) {
	if k == 0 {
		if _, err := lf.ioReader().Peek(1); err != nil {
			return Nil, false
		}
		return String(""), true
	}
	buf := make([]byte, k)
	n, err := io.ReadFull(lf.ioReader(), buf)
	if n == 0 && err != nil && err != io.EOF {
		Errorf("%v", err)
	}
	if n == 0 {
		return Nil, false
	}
	return String(string(buf[:n])), true
}

// ioReadNumber scans the longest byte prefix StrToNum parses and returns it
// as a number, consuming the prefix (and skipped leading spaces) only on
// success. At end of file, or when no prefix parses, it reports false
// without consuming anything.
func (lf *luaFile) ioReadNumber() (Value, bool) {
	r := lf.ioReader()
	var run []byte
	body := false // a non-space byte has entered the run
	for {
		buf, _ := r.Peek(len(run) + 1)
		if len(buf) <= len(run) {
			break // end of input, or the bufio window is full
		}
		c := buf[len(run)]
		if ioSpaceByte(c) {
			if body {
				break // trailing space: leave it for the next read
			}
		} else {
			body = true
		}
		run = append(run, c)
	}
	best, num := 0, 0.0
	for n := 1; n <= len(run); n++ {
		if f, ok := StrToNum(string(run[:n])); ok {
			best, num = n, f
		}
	}
	if best == 0 {
		return Nil, false
	}
	r.Discard(best)
	return Number(num), true
}

// ioCheckFormat validates one read format ("l", "L", "a", "a*", "n", or a
// non-negative integer count), raising bad-argument on anything else.
func ioCheckFormat(name string, v Value, argnum int) {
	switch {
	case v.IsNil(): // the default format, one line
		return
	case v.IsString():
		switch v.Str() {
		case "l", "L", "a", "a*", "n":
			return
		}
	case v.IsNumber():
		if k, ok := toInt64(v); ok && k >= 0 {
			return
		}
	}
	Errorf("bad argument #%d to '%s' (invalid read format)", argnum, name)
}

// ioReadOne applies one read format, returning the value read; ok=false at
// end of file (the caller decides whether that means nil).
func (lf *luaFile) ioReadOne(name string, v Value, argnum int) (Value, bool) {
	lf.ioUsable()
	ioCheckFormat(name, v, argnum)
	switch {
	case v.IsNil():
		return lf.ioReadLine(false)
	case v.IsString():
		switch v.Str() {
		case "L":
			return lf.ioReadLine(true)
		case "a", "a*":
			data, err := io.ReadAll(lf.ioReader())
			if err != nil {
				Errorf("%v", err)
			}
			return String(string(data)), true
		case "n":
			return lf.ioReadNumber()
		default: // "l"
			return lf.ioReadLine(false)
		}
	default: // integer count, already validated by ioCheckFormat
		k, _ := toInt64(v)
		return lf.ioReadCount(k)
	}
}

// ioFileRead applies the read formats in order; the format that hits end of
// file and all later ones come back nil. No formats means one line.
func ioFileRead(_ *Env, lf *luaFile, args []Value) []Value {
	if len(args) == 0 {
		args = []Value{Nil}
	}
	res := make([]Value, 0, len(args))
	for i, v := range args {
		r, ok := lf.ioReadOne("read", v, i+1)
		res = append(res, r)
		if !ok {
			for i++; i < len(args); i++ {
				res = append(res, Nil)
			}
			break
		}
	}
	return res
}

// ioFileWrite converts each argument with tostring rules, writes it and
// returns the handle for chaining.
func ioFileWrite(_ *Env, lf *luaFile, args []Value) []Value {
	lf.ioUsable()
	for _, v := range args {
		lf.ioWriteString(ToString(v))
	}
	return []Value{lf.self}
}

// ioLineFormats validates a read-format list up front, so a bad format is
// an error when the lines iterator is built, not on its first call.
func ioLineFormats(name string, fmts []Value) []Value {
	if len(fmts) == 0 {
		return []Value{Nil} // the default format, one line
	}
	for i, v := range fmts {
		ioCheckFormat(name, v, i+1)
	}
	return fmts
}

// ioLinesIterator builds the for-in iterator over one format list. When
// autoClose is set (io.lines with a filename) the first end-of-file call
// closes the file; later calls raise like any other closed-file use.
func ioLinesIterator(lf *luaFile, fmts []Value, autoClose bool) Value {
	return NewClosure(func(_ *Env, _ []Value) []Value {
		res := make([]Value, 0, len(fmts))
		for i, v := range fmts {
			r, ok := lf.ioReadOne("lines", v, i+1)
			res = append(res, r)
			if !ok {
				if autoClose {
					_ = lf.ioClose()
				}
				for i++; i < len(fmts); i++ {
					res = append(res, Nil)
				}
				break
			}
		}
		return res
	}, "file.lines")
}

// ioFileLines returns an iterator over the handle; the file stays open at
// end of file.
func ioFileLines(_ *Env, lf *luaFile, args []Value) []Value {
	lf.ioUsable()
	return []Value{ioLinesIterator(lf, ioLineFormats("lines", args), false)}
}

// ioFileFlush flushes buffered writes.
func ioFileFlush(_ *Env, lf *luaFile, _ []Value) []Value {
	lf.ioUsable()
	if err := lf.ioFlush(); err != nil {
		return []Value{Nil, String(err.Error())}
	}
	return []Value{True}
}

// ioFileSeek moves the file position, flushing buffered writes first and
// dropping the buffered reader (it is rebuilt on the next read). The offset
// argument is a raw byte offset like C's fseek; the returned position is
// indexed from 1, like Lua's.
func ioFileSeek(_ *Env, lf *luaFile, args []Value) []Value {
	lf.ioUsable()
	whence := "cur"
	if !Arg(args, 0).IsNil() {
		whence = osStr("seek", args, 0)
	}
	off := int64(0)
	if !Arg(args, 1).IsNil() {
		off = osInt("seek", args, 1)
	}
	var w int
	switch whence {
	case "set":
		w = io.SeekStart
	case "cur":
		w = io.SeekCurrent
	case "end":
		w = io.SeekEnd
	default:
		Errorf("bad argument #1 to 'seek' (invalid option '%s')", whence)
	}
	if err := lf.ioFlush(); err != nil {
		return []Value{Nil, String(err.Error())}
	}
	target := off
	if w == io.SeekCurrent && lf.reader != nil {
		// The reader sits ahead of the position a script sees (read-ahead),
		// so "cur" moves from the logical position, not the fd's.
		cur, err := lf.ioFile().Seek(0, io.SeekCurrent)
		if err != nil {
			return []Value{Nil, String(err.Error())}
		}
		target = cur - int64(lf.reader.Buffered()) + off
		w = io.SeekStart
	}
	pos, err := lf.ioFile().Seek(target, w)
	if err != nil {
		return []Value{Nil, String(err.Error())}
	}
	lf.reader = nil
	return []Value{Number(float64(pos) + 1)}
}

// ioCloseResult closes the handle and reports the result the way Lua's
// file:close does: true, or nil plus a message. On a pipe (io.popen) it
// also reaps the child, reporting its exit status the way pclose does:
// nil plus "exit"/"signal" plus the code.
func ioCloseResult(lf *luaFile) []Value {
	if err := lf.ioClose(); err != nil {
		if lf.cancel != nil {
			lf.cancel() // the stream is gone; do not leave the child running
		}
		return []Value{Nil, String(err.Error())}
	}
	if lf.wait == nil {
		return []Value{True}
	}
	werr := lf.wait()
	if lf.cancel != nil {
		lf.cancel()
	}
	return execExitValues(werr)
}

// ioFileClose flushes and closes the handle.
func ioFileClose(_ *Env, lf *luaFile, _ []Value) []Value {
	lf.ioUsable()
	return ioCloseResult(lf)
}

// ioOpenFn implements io.open: a handle, or nil plus a message on failure
// (a missing file is a result, not an error).
func ioOpenFn(_ *Env, args []Value) []Value {
	path := osStr("open", args, 0)
	mode := "r"
	if !Arg(args, 1).IsNil() {
		mode = osStr("open", args, 1)
	}
	f, err := os.OpenFile(path, ioCheckMode(mode), 0666)
	if err != nil {
		return []Value{Nil, String(ioErrMsg(err))}
	}
	return []Value{ioNewHandle(f, true).self}
}

// ioCloseFn implements io.close: with no argument it closes the default
// output. On a pipe this is pclose: the child is reaped and its exit
// status reported.
func ioCloseFn(env *Env, args []Value) []Value {
	lf := ioStateFor(env).output
	if !Arg(args, 0).IsNil() {
		lf = ioHandle("close", args, 0)
	}
	lf.ioUsable()
	return ioCloseResult(lf)
}

// ioFlushFn implements io.flush on the default output.
func ioFlushFn(env *Env, _ []Value) []Value {
	if err := ioStateFor(env).output.ioFlush(); err != nil {
		return []Value{Nil, String(err.Error())}
	}
	return []Value{True}
}

// ioFileOrOpen resolves an io.input/io.output argument: a handle passes
// through, a filename opens with mode (the previous default stays open).
func ioFileOrOpen(name string, args []Value, mode string) *luaFile {
	v := Arg(args, 0)
	if lf := ioFileOf(v); lf != nil {
		return lf
	}
	if v.IsString() || v.IsNumber() {
		path := osStr(name, args, 0)
		f, err := os.OpenFile(path, ioCheckMode(mode), 0666)
		if err != nil {
			Errorf("%s: %v", path, err)
		}
		return ioNewHandle(f, true)
	}
	Errorf("bad argument #1 to '%s' (invalid file)", name)
	return nil
}

// ioInputFn implements io.input.
func ioInputFn(env *Env, args []Value) []Value {
	st := ioStateFor(env)
	if Arg(args, 0).IsNil() {
		return []Value{st.input.self}
	}
	lf := ioFileOrOpen("input", args, "r")
	st.input = lf
	return []Value{lf.self}
}

// ioOutputFn implements io.output.
func ioOutputFn(env *Env, args []Value) []Value {
	st := ioStateFor(env)
	if Arg(args, 0).IsNil() {
		return []Value{st.output.self}
	}
	lf := ioFileOrOpen("output", args, "w")
	st.output = lf
	return []Value{lf.self}
}

// ioLinesFn implements io.lines: with a filename it opens (raising on
// failure) and the iterator closes the file at end of input; without one it
// iterates the default input and never closes.
func ioLinesFn(env *Env, args []Value) []Value {
	fmts := ioLineFormats("lines", Tail(args, 1))
	if Arg(args, 0).IsNil() {
		return []Value{ioLinesIterator(ioStateFor(env).input, fmts, false)}
	}
	path := osStr("lines", args, 0)
	f, err := os.Open(path)
	if err != nil {
		Errorf("%s: %v", path, err)
	}
	return []Value{ioLinesIterator(ioNewHandle(f, true), fmts, true)}
}

// ioReadFn implements io.read on the default input.
func ioReadFn(env *Env, args []Value) []Value {
	return ioFileRead(env, ioStateFor(env).input, args)
}

// ioWriteFn implements io.write on the default output.
func ioWriteFn(env *Env, args []Value) []Value {
	return ioFileWrite(env, ioStateFor(env).output, args)
}

// ioTmpfileFn implements io.tmpfile: a read-write temp file already
// unlinked from its name, like C's tmpfile.
func ioTmpfileFn(_ *Env, _ []Value) []Value {
	f, err := os.CreateTemp("", "lug")
	if err != nil {
		Errorf("%v", err)
	}
	os.Remove(f.Name())
	return []Value{ioNewHandle(f, true).self}
}

// ioPopenFn implements io.popen: run prog through the shell and return a
// file handle over its stdout ("r", the default) or stdin ("w"), or nil
// plus a message when the process could not start. The child's stderr and
// its other standard streams stay attached to the process, as a command
// typed at a shell does. Closing the handle reaps the child, so file:close
// reports its exit status like pclose; a handle nobody closes is reaped
// when the Env's context ends.
func ioPopenFn(env *Env, args []Value) []Value {
	prog := osStr("popen", args, 0)
	mode := "r"
	if !Arg(args, 1).IsNil() {
		mode = osStr("popen", args, 1)
	}
	read := true
	switch mode {
	case "r", "rb":
	case "w", "wb":
		read = false
	default:
		Errorf("bad argument #2 to 'popen' (invalid mode)")
	}

	ctx, cancel := env.operationContext()
	name, sargs := shellCommand(prog)
	proc := exec.CommandContext(ctx, name, sargs...)
	proc.Stderr = os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		cancel()
		return []Value{Nil, String(err.Error())}
	}
	// Each side of the pipe lands where the mode says; the child's other
	// standard streams stay attached to the process.
	proc.Stdin, proc.Stdout = os.Stdin, os.Stdout
	if read {
		proc.Stdout = w // the child writes, Lua reads r
	} else {
		proc.Stdin = r // Lua writes w, the child reads
	}
	if err := proc.Start(); err != nil {
		_ = r.Close()
		_ = w.Close()
		cancel()
		return []Value{Nil, String(err.Error())}
	}
	// The parent drops the end it does not hold, so the child's writes (or
	// reads) see end of stream once it exits.
	if read {
		_ = w.Close()
	} else {
		_ = r.Close()
	}

	// Reap exactly once: the normal path is file:close, but a cancelled Env
	// kills the child through the context and this goroutine reaps it
	// without the handle.
	var once sync.Once
	var waitErr error
	reap := func() error {
		once.Do(func() { waitErr = proc.Wait() })
		return waitErr
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-done:
		case <-ctx.Done():
			reap()
		}
	}()

	file := r
	if !read {
		file = w
	}
	lf := ioNewHandle(file, true)
	lf.cancel = cancel
	lf.wait = func() error {
		close(done)
		return reap()
	}
	return []Value{lf.self}
}

// installIO registers the "io" library.
func installIO(e *Env) {
	st := ioStateFor(e)
	lib := NewTable()
	reg := func(name string, fn Fn) { lib.Set(String(name), NewClosure(fn, "io."+name)) }
	reg("open", ioOpenFn)
	reg("popen", ioPopenFn)
	reg("close", ioCloseFn)
	reg("flush", ioFlushFn)
	reg("input", ioInputFn)
	reg("lines", ioLinesFn)
	reg("output", ioOutputFn)
	reg("read", ioReadFn)
	reg("tmpfile", ioTmpfileFn)
	reg("write", ioWriteFn)
	lib.Set(String("stdin"), st.input.self)
	lib.Set(String("stdout"), st.output.self)
	lib.Set(String("stderr"), st.stderr.self)
	e.Set("io", TableVal(lib))
}
