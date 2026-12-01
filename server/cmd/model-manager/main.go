package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ncruces/go-sqlite3/driver"
	_ "github.com/ncruces/go-sqlite3/embed"
	_ "github.com/ncruces/go-sqlite3/vfs/adiantum"
	appdb "github.com/qq788538-dotcom/tvmao-drama/server/internal/db"
)

const realDBName = "data.db"

type model struct {
	ID               int64           `json:"id"`
	Type             string          `json:"type"`
	Name             string          `json:"name"`
	ModelID          string          `json:"modelId"`
	BasePath         string          `json:"basePath"`
	Enabled          bool            `json:"enabled"`
	Hidden           bool            `json:"hidden"`
	SortOrder        int             `json:"sortOrder"`
	RequestTemplate  json.RawMessage `json:"requestTemplate"`
	PollingTemplate  json.RawMessage `json:"pollingTemplate,omitempty"`
	UISchema         json.RawMessage `json:"uiSchema,omitempty"`
	BillingConfig    json.RawMessage `json:"billingConfig,omitempty"`
	GenControl       json.RawMessage `json:"genControl,omitempty"`
	ImageInputFormat string          `json:"imageInputFormat"`
	ImageRequestMode string          `json:"imageRequestMode"`
	AdminNote        string          `json:"adminNote,omitempty"`
	PriceNote        string          `json:"priceNote,omitempty"`
	UpstreamBaseURL  string          `json:"upstreamBaseUrl,omitempty"`
}

type config struct {
	DB        string
	BackupDir string
	Apply     bool
}

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		os.Exit(1)
	}
}

func run(args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("model-manager", flag.ContinueOnError)
	fs.SetOutput(errOut)
	dbPath := fs.String("db", "", "数据库路径（默认工作目录下 tvmao.db）")
	backupDir := fs.String("backup-dir", "", "备份目录（默认数据库同目录）")
	apply := fs.Bool("apply", false, "执行写入；默认仅预览")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return errors.New("用法：list | clone --from <modelId> --as <modelId> | update --model <modelId> [字段...] | delete --model <modelId> --confirm")
	}
	p := *dbPath
	if p == "" {
		p = filepath.Join(".", realDBName)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return err
	}
	c := config{DB: abs, BackupDir: *backupDir, Apply: *apply}
	switch fs.Arg(0) {
	case "list":
		return list(c, out)
	case "clone":
		return clone(c, fs.Args()[1:], out)
	case "update":
		return update(c, fs.Args()[1:], out)
	case "delete":
		return remove(c, fs.Args()[1:], out)
	default:
		return fmt.Errorf("未知命令 %q", fs.Arg(0))
	}
}

func openRead(path string) (*sql.DB, error) {
	dsn, err := appdb.EncryptedURI(path)
	if err != nil { return nil, err }
	db, err := driver.Open(dsn + "&mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(3000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err = db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func readModels(db *sql.DB, where string, args ...any) ([]model, error) {
	q := `SELECT id,type,name,model_id,base_path,enabled,hidden,sort_order,request_template,polling_template,ui_schema,billing_config,gen_control,image_input_format,image_request_mode,admin_note,price_note,upstream_base_url FROM model_configs` + where
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []model
	for rows.Next() {
		var m model
		var req, poll, ui, bill, gen sql.NullString
		if err := rows.Scan(&m.ID, &m.Type, &m.Name, &m.ModelID, &m.BasePath, &m.Enabled, &m.Hidden, &m.SortOrder, &req, &poll, &ui, &bill, &gen, &m.ImageInputFormat, &m.ImageRequestMode, &m.AdminNote, &m.PriceNote, &m.UpstreamBaseURL); err != nil {
			return nil, err
		}
		m.RequestTemplate = json.RawMessage(req.String)
		if poll.Valid {
			m.PollingTemplate = json.RawMessage(poll.String)
		}
		if ui.Valid {
			m.UISchema = json.RawMessage(ui.String)
		}
		if bill.Valid {
			m.BillingConfig = json.RawMessage(bill.String)
		}
		if gen.Valid {
			m.GenControl = json.RawMessage(gen.String)
		}
		result = append(result, m)
	}
	return result, rows.Err()
}

func list(c config, out io.Writer) error {
	db, err := openRead(c.DB)
	if err != nil {
		return err
	}
	defer db.Close()
	ms, err := readModels(db, " ORDER BY sort_order,id")
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(ms)
}

func parseFlags(args []string) (map[string]string, error) {
	m := map[string]string{}
	for i := 0; i < len(args); i++ {
		if !strings.HasPrefix(args[i], "--") {
			continue
		}
		kv := strings.SplitN(strings.TrimPrefix(args[i], "--"), "=", 2)
		if len(kv) == 2 {
			m[kv[0]] = kv[1]
		} else if i+1 < len(args) {
			i++
			m[kv[0]] = args[i]
		} else {
			return nil, fmt.Errorf("参数 %q 缺少值", args[i])
		}
	}
	return m, nil
}

func clone(c config, args []string, out io.Writer) error {
	f, err := parseFlags(args)
	if err != nil {
		return err
	}
	from, to := f["from"], f["as"]
	if from == "" || to == "" {
		return errors.New("clone 需要 --from 和 --as")
	}
	if !validModelID(to) {
		return errors.New("目标 modelId 只能包含字母、数字、点、下划线和连字符")
	}
	db, err := openRead(c.DB)
	if err != nil {
		return err
	}
	defer db.Close()
	ms, err := readModels(db, " WHERE model_id = ?", from)
	if err != nil {
		return err
	}
	if len(ms) != 1 {
		return errors.New("源模型不存在")
	}
	if x, _ := readModels(db, " WHERE model_id = ?", to); len(x) > 0 {
		return errors.New("目标 modelId 已存在")
	}
	m := ms[0]
	m.ID = 0
	m.Name = to
	m.ModelID = to
	return write(c, "clone", m, out)
}

func update(c config, args []string, out io.Writer) error {
	f, err := parseFlags(args)
	if err != nil {
		return err
	}
	id := f["model"]
	if id == "" {
		return errors.New("update 需要 --model")
	}
	db, err := openRead(c.DB)
	if err != nil {
		return err
	}
	defer db.Close()
	ms, err := readModels(db, " WHERE model_id = ?", id)
	if err != nil {
		return err
	}
	if len(ms) != 1 {
		return errors.New("模型不存在")
	}
	m := ms[0]
	for k, v := range f {
		switch k {
		case "name":
			m.Name = v
		case "base-path":
			m.BasePath = v
		case "type":
			m.Type = v
		case "enabled":
			m.Enabled = v == "true"
		case "hidden":
			m.Hidden = v == "true"
		case "sort-order":
			m.SortOrder, _ = strconv.Atoi(v)
		case "admin-note":
			m.AdminNote = v
		case "price-note":
			m.PriceNote = v
		case "upstream-base-url":
			m.UpstreamBaseURL = v
		case "model":
		default:
			return fmt.Errorf("不允许更新字段 %q", k)
		}
	}
	return write(c, "update", m, out)
}

func remove(c config, args []string, out io.Writer) error {
	f, err := parseFlags(args)
	if err != nil {
		return err
	}
	if f["confirm"] != "yes" {
		return errors.New("删除必须显式传入 --confirm yes")
	}
	id := f["model"]
	if id == "" {
		return errors.New("delete 需要 --model")
	}
	db, err := openRead(c.DB)
	if err != nil {
		return err
	}
	defer db.Close()
	ms, err := readModels(db, " WHERE model_id = ?", id)
	if err != nil {
		return err
	}
	if len(ms) != 1 {
		return errors.New("模型不存在")
	}
	return write(c, "delete", ms[0], out)
}

func write(c config, op string, m model, out io.Writer) error {
	payload := map[string]any{"operation": op, "model": m, "dryRun": !c.Apply}
	if !c.Apply {
		return json.NewEncoder(out).Encode(payload)
	}
	return errors.New("写入功能尚未通过安全验证，当前仅支持 list 和 dry-run") /*if err:=lockDB(c.DB);err!=nil{return err};defer unlockDB(c.DB);backup,err:=backupEncrypted(c);if err!=nil{return err};db,err:=sql.Open("sqlite3",c.DB);if err!=nil{return err};defer db.Close();tx,err:=db.Begin();if err!=nil{return err};defer tx.Rollback();if op=="delete" {_,err=tx.Exec(`DELETE FROM model_configs WHERE model_id=?`,m.ModelID)} else {_,err=tx.Exec(`INSERT INTO model_configs (type,name,model_id,base_path,enabled,hidden,sort_order,request_template,polling_template,ui_schema,billing_config,gen_control,image_input_format,image_request_mode,admin_note,price_note,upstream_base_url,upstream_api_key) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,m.Type,m.Name,m.ModelID,m.BasePath,m.Enabled,m.Hidden,m.SortOrder,string(m.RequestTemplate),nullable(m.PollingTemplate),nullable(m.UISchema),nullable(m.BillingConfig),nullable(m.GenControl),m.ImageInputFormat,m.ImageRequestMode,m.AdminNote,m.PriceNote,m.UpstreamBaseURL,"-")};if err!=nil{return err};if err=tx.Commit();err!=nil{return err};if err=integrity(db);err!=nil{return fmt.Errorf("完整性检查失败，备份保留在 %s: %w",backup,err)};return json.NewEncoder(out).Encode(map[string]any{"operation":op,"applied":true,"backup":backup}) */
}

func nullable(r json.RawMessage) any {
	if len(r) == 0 {
		return nil
	}
	return string(r)
}
func validModelID(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !(r == '-' || r == '_' || r == '.' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}
func lockDB(path string) error {
	f, err := os.OpenFile(path+".model-manager.lock", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("数据库可能被其他工具占用，无法取得独占锁: %w", err)
	}
	f.Close()
	return nil
}
func unlockDB(path string) { _ = os.Remove(path + ".model-manager.lock") }
func integrity(db *sql.DB) error {
	var s string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&s); err != nil {
		return err
	}
	if s != "ok" {
		return errors.New(s)
	}
	return nil
}

func backupEncrypted(c config) (string, error) {
	src, err := os.ReadFile(c.DB)
	if err != nil {
		return "", err
	}
	dir := c.BackupDir
	if dir == "" {
		dir = filepath.Dir(c.DB)
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	keyText := os.Getenv("TVMAO_BACKUP_KEY")
	if keyText == "" {
		return "", errors.New("写入前必须设置 TVMAO_BACKUP_KEY（不写入文件）")
	}
	key := sha256.Sum256([]byte(keyText))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return "", err
	}
	data := gcm.Seal(nonce, nonce, src, nil)
	sum := sha256.Sum256(src)
	name := filepath.Join(dir, fmt.Sprintf("tvmao-%s.db.enc", time.Now().Format("20060102-150405")))
	if err = os.WriteFile(name, append([]byte(base64.StdEncoding.EncodeToString(data)+"\n"), []byte(fmt.Sprintf("sha256:%x\n", sum))...), 0600); err != nil {
		return "", err
	}
	return name, nil
}
