package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	_ "github.com/ncruces/go-sqlite3/driver"
)

const schema = `
CREATE TABLE IF NOT EXISTS users(
  id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE COLLATE NOCASE, pass TEXT NOT NULL,
  role TEXT NOT NULL, totp TEXT NOT NULL DEFAULT '', totp_last INTEGER NOT NULL DEFAULT 0, created INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS sessions(
  hash TEXT PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, expires INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS machines(
  id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE COLLATE NOCASE, mac TEXT UNIQUE, ip TEXT NOT NULL DEFAULT '',
  console TEXT NOT NULL, node TEXT NOT NULL DEFAULT '', vmid INTEGER NOT NULL DEFAULT 0,
  agent_hash TEXT NOT NULL DEFAULT '', profile TEXT NOT NULL DEFAULT '{}', notes TEXT NOT NULL DEFAULT '',
  demo INTEGER NOT NULL DEFAULT 0, last_seen INTEGER NOT NULL DEFAULT 0, created INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS discovered(
  mac TEXT PRIMARY KEY, ip TEXT NOT NULL, vendor TEXT NOT NULL, product TEXT NOT NULL, platform TEXT NOT NULL, seen INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS images(
  id INTEGER PRIMARY KEY, name TEXT NOT NULL, kind TEXT NOT NULL, status TEXT NOT NULL, error TEXT NOT NULL DEFAULT '',
  size INTEGER NOT NULL DEFAULT 0, sha256 TEXT NOT NULL DEFAULT '', spec TEXT NOT NULL DEFAULT '{}', created INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS jobs(
  id INTEGER PRIMARY KEY, machine_id INTEGER NOT NULL REFERENCES machines(id) ON DELETE CASCADE,
  image_id INTEGER NOT NULL, image_name TEXT NOT NULL, status TEXT NOT NULL, token TEXT NOT NULL UNIQUE,
  params TEXT NOT NULL, boots INTEGER NOT NULL DEFAULT 0, created INTEGER NOT NULL, updated INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS job_events(
  id INTEGER PRIMARY KEY, job_id INTEGER NOT NULL REFERENCES jobs(id) ON DELETE CASCADE, ts INTEGER NOT NULL, text TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS audit(
  id INTEGER PRIMARY KEY, ts INTEGER NOT NULL, user TEXT NOT NULL, ip TEXT NOT NULL, action TEXT NOT NULL, target TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS settings(key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS hostkeys(host TEXT PRIMARY KEY, key TEXT NOT NULL);
`

func openDB(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite3", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(wal)&_pragma=foreign_keys(on)&_pragma=synchronous(normal)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	if _, err := db.Exec(schema); err != nil {
		return nil, err
	}
	return db, nil
}

func now() int64 { return time.Now().Unix() }

func (s *Server) setting(key string, v any) bool {
	var str string
	if s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&str) != nil {
		return false
	}
	return json.Unmarshal([]byte(str), v) == nil
}

func (s *Server) saveSetting(key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, string(b))
	return err
}

func (s *Server) audit(user, ip, action, target string) {
	s.db.Exec(`INSERT INTO audit(ts,user,ip,action,target) VALUES(?,?,?,?,?)`, now(), user, ip, action, target)
	s.db.Exec(`DELETE FROM audit WHERE id <= (SELECT MAX(id) FROM audit) - 5000`)
}

func notFound(err error) bool { return errors.Is(err, sql.ErrNoRows) }
