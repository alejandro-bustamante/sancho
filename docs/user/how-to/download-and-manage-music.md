# Download and manage music

This guide covers the tasks in the Sancho web interface: search, download, library, playback, removal and album covers.

## Register and sign in

The login page lets you create an account ("Regístrate") or sign in ("Iniciar sesión"). Sancho stores passwords as bcrypt hashes. Your session stays signed in on that browser until you select "Cerrar sesión" or clear browser data.

## Search for a track

In the "Búsqueda" tab, type a title in the search bar and press Enter or select "Buscar". Results come from the default source (Qobuz by default, or Deezer) through streamrip. Each card shows the cover, title, artist, album and duration.

## Listen to a sample

Select "Escuchar muestra" on a track card. Sancho requests a short preview from Deezer and shows an inline audio player.

## Download a track

Select "Descargar". Sancho sends the download request for the signed-in user with quality level 2. You get one of these outcomes:

- **Already in your library**: Sancho reports that the track exists and does nothing.
- **Already downloaded by another user**: Sancho creates a link in your folder and points to the existing file.
- **New download**: streamrip downloads the track, Sancho reads its metadata, moves it into the global library, links it to you and records the download.

A notification follows the download until it succeeds or fails. If streamrip rejects the track or the network fails, the notification shows the error. Downloads run one at a time, so a new download waits until the running one finishes.

The web interface has no button to change the provider or upgrade a track. Those actions are API calls: see the [HTTP API reference](../../dev/reference/http-api.md).

## Play from your library

Open the "Librería" tab. Your tracks appear in a table with cover, title, album, artist and duration. Use the filter box to narrow the list by title, artist or album.

Select the play button on a row. The player bar at the bottom streams the track from the server and keeps playing while you change tabs. Use its play/pause button and the audio controls to seek.

## Remove a track from your library

Select the delete action on a row and confirm. Sancho removes your link and your `user_track` entry. If no other user links to the track, Sancho also deletes the audio file and its database records. Empty artist and album folders are removed.

The original audio file of a track that other users still have stays in the global library.

## Generate album covers

Open the "Configuración" tab. Select "Generar Miniaturas". Sancho finds albums without a cover path and, for each one, extracts a reduced cover image from the first track of the album with ffmpeg. A progress bar shows processed and total albums. Albums that fail are marked as processed with a placeholder path.

Covers appear next to tracks in the "Librería" tab.

## Index music that is already on disk

The server exposes an index endpoint for tracks that were copied into the library folder outside the web interface. It starts a background walk of the given folder, reads each audio file's tags, registers it and links it to the given user.

There is no button for this in the web interface today; it is an API call. See the [HTTP API reference](../../dev/reference/http-api.md).
