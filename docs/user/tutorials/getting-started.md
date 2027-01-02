# Getting started with Sancho

This tutorial takes you from an empty server to playing a track in your browser. You need Docker and a Qobuz account.

## 1. Start the container

Create two folders on the host: one for the database and one for the music libraries.

```bash
mkdir -p /path/to/config /path/to/libraries

docker run -d -p 5400:5400 \
  --name=sancho \
  --volume /path/to/config:/data \
  --volume /path/to/libraries:/sancho \
  --env QOBUZ_PASSWORD_OR_TOKEN="your_qobuz_token" \
  --env QOBUZ_USER_ID="your_qobuz_user_id" \
  --env QOBUZ_APP_ID="your_qobuz_app_id" \
  --env QOBUZ_SECRETS="app_secret_1,app_secret_2" \
  --restart=unless-stopped \
  alebdc/sancho:latest
```

Sancho writes the Qobuz values into the streamrip configuration when the container starts. The server listens on port `5400`. Qobuz is the default source; to use Deezer instead, set `DEEZER_ARL` and `SANCHO_SOURCE=deezer`.

## 2. Open the web interface

Open `http://localhost:5400` in a browser. You see the login page.

## 3. Create your account

Select "Regístrate", enter a username, a password and an email, and submit. Sancho creates the user and signs you in.

## 4. Find a track

Use the search bar in the "Búsqueda" tab and press Enter or select "Buscar". Sancho asks streamrip to search Qobuz and lists the results as track cards.

Select "Escuchar muestra" on a card to hear a short preview from Deezer.

## 5. Download the track

Select "Descargar" on a card. Sancho starts the download and a notification shows progress: downloading, indexing, then done. When it finishes, the track is in the global library and a symbolic link to it is in your personal folder.

## 6. Play it

Open the "Librería" tab. Your track appears in the table. Select the play button to start playback. A player bar stays at the bottom of the page while you move between tabs.

## Next steps

- Run Sancho with persistent configuration and upgrades: [Run Sancho with Docker](../how-to/run-with-docker.md).
- Manage downloads, removal and album covers: [Download and manage music](../how-to/download-and-manage-music.md).
- Understand how libraries and links work: [Libraries and symbolic links](../explanation/libraries.md).
