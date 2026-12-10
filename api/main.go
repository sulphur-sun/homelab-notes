package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"time"
	"uuid"

	"github.com/joho/godotenv"
)

// -- structs --

type Note struct {
	Name string
	Text string
	Id   uuid.UUID
}

type Folder struct {
	Name string
}

type Item struct {
	Type   string
	Note   *Note
	Folder *Folder
}

// --- config\utility---

type Config struct {
	Port   string
	DbPort string
	Host   string
}

type Server struct {
	cfg    Config
	client *http.Client
	tmpl   *template.Template
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func loadConfig() Config {
	return Config{
		Port:   getEnv("GO_PORT", "8090"),
		DbPort: getEnv("DB_PORT", "8091"),
		Host:   getEnv("HOST", "localhost"),
	}
}

func NewServer(cfg Config) *Server {
	return &Server{
		cfg:    cfg,
		client: &http.Client{Timeout: 5 * time.Second},
		tmpl:   template.Must(template.ParseGlob("templates/*.html")),
	}
}

func (s *Server) dbURL(path string) string {
	return fmt.Sprintf("http://%s:%s%s", s.cfg.Host, s.cfg.DbPort, path)
}

func (it *Item) UnmarshalJSON(data []byte) error {
	var probe struct {
		Type string
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return err
	}
	it.Type = probe.Type

	switch probe.Type {
	case "Note":
		it.Note = new(Note)
		return json.Unmarshal(data, it.Note)
	case "Folder":
		it.Folder = new(Folder)
		return json.Unmarshal(data, it.Folder)
	default:
		return fmt.Errorf("Unknown item type: %q", probe.Type)
	}
}

// --- endpoints ---

func (s *Server) root(w http.ResponseWriter, r *http.Request) {
	body, err := s.dbGet(s.dbURL("/root"))
	if err != nil {
		http.Error(w, "upstream: "+err.Error(), http.StatusBadGateway)
		return
	}

	var dirs []string
	err = json.Unmarshal(body, &dirs)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	fmt.Printf("root response: %s", body)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, "root.html",
		struct{ Folders []string }{Folders: dirs}); err != nil {
		log.Printf("template: %v", err)
	}
}

func (s *Server) writeNote(w http.ResponseWriter, r *http.Request) {
	dir := r.PathValue("Name")

	if r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := s.tmpl.ExecuteTemplate(w, "new_note.html",
			struct{ Folder string }{Folder: dir}); err != nil {
			log.Printf("template: %v", err)
		}
		return
	}

	name := r.FormValue("name")
	text := r.FormValue("text")
	note := Note{Name: name, Text: text, Id: uuid.Nil()}

	if _, err := s.dbPost(s.dbURL("/notes/"+url.PathEscape(dir)), note); err != nil {
		http.Error(w, "upstream: "+err.Error(), http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, "/notes/"+url.PathEscape(dir), http.StatusSeeOther)
}

func (s *Server) listItems(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("Name")

	body, err := s.dbGet(s.dbURL("/notes/" + url.PathEscape(name)))
	if err != nil {
		http.Error(w, "upstream: "+err.Error(), http.StatusBadGateway)
		return
	}

	var notes []Note
	if err := json.Unmarshal(body, &notes); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, "notes.html",
		struct {
			Folder string
			Notes  []Note
		}{Folder: name, Notes: notes}); err != nil {
		log.Printf("template: %v", err)
	}
}

func (s *Server) addFolder(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		s.tmpl.ExecuteTemplate(w, "new_folder.html", nil)
	} else {
		name := r.FormValue("name")
		resp, err := s.dbPost(s.dbURL("/add_folder"), name)
		if err != nil {
			http.Error(w, "upstream: "+err.Error(), http.StatusBadGateway)
			return
		}
		log.Printf("%s", resp)
		http.Redirect(w, r, "/notes", http.StatusSeeOther)
	}
}

func (s *Server) deleteNote(w http.ResponseWriter, r *http.Request) {
	folder := r.PathValue("Name")
	id := r.PathValue("Id")

	req, err := http.NewRequest(http.MethodDelete,
		s.dbURL("/notes/"+url.PathEscape(folder)+"/delete/"+url.PathEscape(id)), nil)
	if err != nil {
		http.Error(w, "upstream: "+err.Error(), http.StatusBadGateway)
		return
	}
	if _, err := s.makeRequest(req); err != nil {
		http.Error(w, "upstream: "+err.Error(), http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, "/notes/"+url.PathEscape(folder), http.StatusSeeOther)
}

// --- requests: polymorph functions sending\getting data from db ---

func (s *Server) dbDel() {} // POLYMORPH del request

func (s *Server) dbGet(endpoint string) ([]byte, error) {
	request, err := http.NewRequest("GET", endpoint, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Add("Accept", "application/json")

	return s.makeRequest(request)
}

func (s *Server) dbPost(endpoint string, data any) ([]byte, error) {
	json, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("dbPost: %w", err)
	}

	request, err := http.NewRequest("POST", endpoint, bytes.NewReader(json))
	if err != nil {
		return nil, fmt.Errorf("dbPost: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")

	return s.makeRequest(request)
}

func (s *Server) makeRequest(request *http.Request) ([]byte, error) {
	resp, err := s.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("makeRequest: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("makeRequest: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		log.Printf("upstream: %s", body)
		return nil, fmt.Errorf("status: %s", resp.Status)
	}
	return body, nil
}

func main() {
	godotenv.Load()

	cfg := loadConfig()
	srv := NewServer(cfg)

	fs := http.FileServer(http.Dir("icons"))

	mux := http.NewServeMux()
	mux.Handle("/icons/", http.StripPrefix("/icons/", fs))
	mux.HandleFunc("/", srv.root)
	mux.HandleFunc("/notes/{Name}", srv.listItems)
	mux.HandleFunc("/notes/{Name}/new", srv.writeNote)
	mux.HandleFunc("/notes/{Name}/delete/{Id}", srv.deleteNote)
	mux.HandleFunc("/add_folder", srv.addFolder)

	log.Fatal(http.ListenAndServe(":"+cfg.Port, mux))
}
