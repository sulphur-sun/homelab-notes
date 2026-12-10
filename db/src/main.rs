use axum::{Json, Router, extract::{self, State, Path}, routing::post, routing::get, routing::delete};
use tokio;
use uuid::Uuid;
use std::{fs::{self, create_dir_all}, path::PathBuf};
use std::env;
use serde::{Deserialize, Serialize};

#[derive(Clone)]
struct Config {
    pub host: String,
    pub db_port: u16,
    pub db_dir: PathBuf,
}

#[derive(Deserialize, Serialize)]
struct Note{
    Name: String,
    Text: String,
    Id: Uuid,
}

impl Config {
    pub fn from_env() -> Result<Self, Box<dyn std::error::Error>> {
        dotenvy::dotenv().ok();

        let host = env::var("HOST")
            .expect("Переменная окружения HOST должна быть установлена");

        let db_dir_str = env::var("DB_DIR")
            .expect("Переменная окружения DB_DIR должна быть установлена");
        let db_port = env::var("DB_PORT")
            .expect("Переменная окружения DB_PORT должна быть установлена")
            .parse::<u16>()
            .expect("DB_PORT должен быть числом от 0 до 65535");
        let db_dir = PathBuf::from(db_dir_str);
        
        Ok(Self {host, db_port, db_dir})
    }
}

async fn root(State(config): State<Config>) -> Json<Vec<String>>{
    let mut paths = tokio::fs::read_dir(config.db_dir).await.unwrap();
    let mut data: Vec<String> = Vec::new();

    loop {
        if let Some(entry) = paths.next_entry().await.unwrap() {
            let path = entry.path();
            if path.is_dir() {
                let dir = path.file_name().and_then(|n| n.to_str()).unwrap();
                data.push(dir.to_string());
            } 
        } else{
            break;
        }
    }
    Json(data)
    
}

async fn store_note(State(config): State<Config>, Path(name): Path<String>, extract::Json(mut payload): extract::Json<Note>) -> Result<(), axum::http::StatusCode> {
    payload.Id = Uuid::new_v4();
    let bytes = serde_json::to_vec(&payload)
        .map_err(|_| axum::http::StatusCode::INTERNAL_SERVER_ERROR)?;
    let path = config.db_dir.join(&name).join(format!("{}.json", payload.Id));
    tokio::fs::write(path, bytes)
        .await
        .map_err(|_| axum::http::StatusCode::INTERNAL_SERVER_ERROR)?;
    Ok(())
}

async fn list_items(State(config): State<Config>, Path(name): Path<String>) -> Json<Vec<Note>>{
    
    let mut paths = tokio::fs::read_dir(config.db_dir.join(name)).await.unwrap();
    let mut data: Vec<Note> = Vec::new();

    loop {
        if let Some(entry) = paths.next_entry().await.unwrap() {
            let path = entry.path();
            if path.is_file() {
                let file = tokio::fs::read(path).await.unwrap();
                data.push(serde_json::from_slice(&file).unwrap());
            } 
        } else{
            break;
        }
    }
    Json(data)
}

async fn delete_note(State(config): State<Config>, Path((folder, id)): Path<(String, Uuid)>) -> Result<(), axum::http::StatusCode> {
    let file = config.db_dir.join(&folder).join(format!("{}.json", id));
    tokio::fs::remove_file(file).await.map_err(|_| axum::http::StatusCode::NOT_FOUND)?;
    Ok(())
}

async fn add_folder(State(config): State<Config>, extract::Json(payload): extract::Json<String>){
    let folder = std::env::current_dir().unwrap().join(&config.db_dir).join(payload);
    create_dir_all(&folder).unwrap();
}

fn app(config: Config) -> Router {
    Router::new()
        .route("/notes/{name}", post(store_note).get(list_items))
        .route("/notes/{folder}/delete/{id}", delete(delete_note))
        .route("/add_folder", post(add_folder))
        .route("/root", get(root)).with_state(config)
}

#[tokio::main]
async fn main() -> Result<(), Box<dyn std::error::Error>>{
    let config = Config::from_env()?;
    
    let data_dir = std::env::current_dir()?.join(&config.db_dir);
    create_dir_all(&data_dir)?; 

    let addr = format!("{}:{}", config.host, config.db_port);
    let listener = tokio::net::TcpListener::bind(&addr).await?;
    axum::serve(listener, app(config)).await?;
    
    Ok(())
}
