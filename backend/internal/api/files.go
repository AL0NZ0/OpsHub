package api

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"mime"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/pkg/sftp"
)

const maxPackage = 2 << 30

func validPart(name string) bool {
	return name != "" && name != "." && name != ".." && len(name) <= 255 && !strings.ContainsAny(name, "/\\\x00\n\r")
}
func (s *Server) files(c *gin.Context, op string) {
	t := s.target(c)
	if t == nil {
		return
	}
	p := c.Query("path")
	if p == "" && op == "list" {
		p = "."
	}
	if (p != "." || op != "list") && !path.IsAbs(p) || len(p) > 4096 || strings.ContainsAny(p, "\x00\r\n") || path.Clean(p) != p || p == "/" && op != "list" {
		Fail(c, 400, "请选择有效的远端路径")
		return
	}
	name := c.Query("name")
	if op == "rename" && !validPart(name) {
		Fail(c, 400, "请输入有效文件名")
		return
	}
	if op == "upload" && (c.Request.ContentLength < 0 || c.Request.ContentLength > maxPackage) {
		Fail(c, 413, "请上传不超过 2 GiB 且长度已知的文件")
		return
	}
	detail := c.MustGet("audit_detail").(map[string]any)
	detail["path"] = p
	if op == "rename" {
		detail["newName"] = name
	}
	timeout := 45 * time.Second
	if op == "upload" || op == "download" {
		timeout = time.Hour
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), timeout)
	defer cancel()
	client, err := s.connectSSH(c, ctx, t)
	if err != nil {
		Fail(c, 502, err.Error())
		return
	}
	defer client.Close()
	stop := context.AfterFunc(ctx, func() { client.Close() })
	defer stop()
	fs, err := sftp.NewClient(client)
	if err != nil {
		Fail(c, 502, "无法启动 SFTP，请检查远端服务配置")
		return
	}
	defer fs.Close()
	switch op {
	case "list":
		dir, e := fs.RealPath(p)
		if e != nil {
			fileErr(c, e)
			return
		}
		entries, e := fs.ReadDirContext(ctx, dir)
		if e != nil {
			fileErr(c, e)
			return
		}
		rows := make([]gin.H, 0, len(entries))
		for _, f := range entries {
			if !validPart(f.Name()) {
				continue
			}
			kind := "special"
			switch {
			case f.IsDir():
				kind = "dir"
			case f.Mode().IsRegular():
				kind = "file"
			case f.Mode()&os.ModeSymlink != 0:
				kind = "link"
			}
			rows = append(rows, gin.H{"name": f.Name(), "kind": kind, "size": f.Size(), "mode": f.Mode().String(), "modified": f.ModTime()})
		}
		OK(c, gin.H{"path": dir, "items": rows})
		return
	case "mkdir":
		err = fs.Mkdir(p)
	case "rename":
		err = fs.Rename(p, path.Join(path.Dir(p), name))
	case "remove":
		f, e := fs.Lstat(p)
		if e != nil {
			fileErr(c, e)
			return
		}
		if f.IsDir() {
			err = fs.RemoveDirectory(p)
		} else {
			err = fs.Remove(p)
		}
	case "upload":
		err = uploadPackage(fs, p, c.Request.Body, c.Request.ContentLength)
		detail["bytes"] = c.Request.ContentLength
	case "download":
		info, e := fs.Lstat(p)
		if e != nil {
			fileErr(c, e)
			return
		}
		if !info.Mode().IsRegular() {
			Fail(c, 400, "仅支持下载普通文件")
			return
		}
		file, e := fs.Open(p)
		if e != nil {
			fileErr(c, e)
			return
		}
		defer file.Close()
		c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(p)}))
		c.Header("Content-Length", strconv.FormatInt(info.Size(), 10))
		c.Header("Content-Type", "application/octet-stream")
		c.Writer.WriteHeaderNow()
		n, e := io.CopyN(c.Writer, file, info.Size())
		detail["bytes"] = n
		if e != nil {
			c.Set("audit_result", "failed")
		}
		return
	}
	if err != nil {
		fileErr(c, err)
		return
	}
	OK(c, true)
}

// 同目录临时文件写完整后，使用标准 SFTP rename 发布，不覆盖已有包。
func uploadPackage(fs *sftp.Client, p string, src io.Reader, size int64) error {
	if _, err := fs.Lstat(p); err == nil {
		return os.ErrExist
	} else if !os.IsNotExist(err) {
		return err
	}
	tmp := path.Join(path.Dir(p), ".opshub-"+rand.Text()+".part")
	f, err := fs.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if err != nil {
		return err
	}
	_, err = io.CopyN(f, src, size)
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = fs.Rename(tmp, p)
	}
	if err != nil {
		_ = fs.Remove(tmp)
	}
	return err
}
func fileErr(c *gin.Context, err error) {
	switch {
	case errors.Is(err, os.ErrExist):
		Fail(c, 409, "同名文件已存在，请先重命名")
	case os.IsNotExist(err):
		Fail(c, 404, "远端路径不存在")
	case os.IsPermission(err):
		Fail(c, 403, "远端账号没有此操作权限")
	default:
		Fail(c, 502, "远端操作失败，请检查目录、重名、空间或权限，目录须为空才能删除")
	}
}
