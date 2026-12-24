# Sancho como servicio de API (`/api/v1`)

Este documento explica quÃ© agrega la API v1, cÃ³mo convive con la web de siempre, dÃ³nde estÃ¡ cada parte del cÃ³digo y cÃ³mo actualizar un Sancho en uso sin perder nada.

Los cambios llegan en 3 PRs encadenados. Cada uno agrega su secciÃ³n a este documento:

| PR | QuÃ© agrega | MigraciÃ³n |
| --- | --- | --- |
| 1. Base de la API | Cuentas y estado del plan, cambio de claves, errores claros, bÃºsqueda en Qobuz o Deezer, clave de la API | Ninguna |
| 2. Cola y biblioteca | Cola de descargas que sobrevive a reinicios, revisar quÃ© canciones faltan, canciones por usuario | `0008` (tabla nueva) |
| 3. Calidad | Calidad de cada archivo, revisiÃ³n de la biblioteca, cambio seguro por una versiÃ³n mejor | `0009` (tabla nueva) |

## QuÃ© sigue igual y quÃ© cambia

**La web de siempre sigue funcionando** (es la parte *legacy*). Con la configuraciÃ³n por defecto (`SANCHO_WEB=on` y sin `SANCHO_API_KEY`):

- La web se sirve igual, en las mismas rutas.
- Las rutas viejas (`/api/search`, `/api/downloads`, `/api/downloads/:id/status`, `/api/tracks`, `/api/users/...`) responden con la misma forma. Solo suman un campo `code` cuando hay error, para saber quÃ© pasÃ³.
- No hace falta ninguna clave nueva.

**Lo nuevo vive aparte**, bajo `/api/v1`, con sus propios archivos (`*_v1.go`, `v1.go`). La web no usa esas rutas.

**Lo que sÃ­ cambia por dentro**, aunque la web no lo note:

| Antes | Ahora | Por quÃ© |
| --- | --- | --- |
| Si `rip` fallaba, el error llegaba vacÃ­o (solo se leÃ­a stderr) | Se lee tambiÃ©n stdout y el error se explica (`no_subscription`, `invalid_credentials`, ...) | Era la causa de que la bÃºsqueda "no funcionara" sin decir nada |
| Las descargas corrÃ­an en paralelo y su estado vivÃ­a en memoria | Desde el PR 2, pasan por la cola: una a la vez, guardadas en la base | Un reinicio ya no pierde descargas, y no se pide lo mismo dos veces a la cuenta |
| El campo `quality` de la ruta vieja de descarga se usaba tal cual | Se acepta pero se ignora: siempre se pide FLAC (nivel 2), lo que la web siempre pidiÃ³ | Evita que otro cliente cambie la calidad sin querer |
| Las claves de Qobuz iban en el archivo de config | Se arma una config temporal para cada ejecuciÃ³n de `rip` y se borra despuÃ©s | Las claves nunca aparecen en la lÃ­nea de comandos ni en los logs |
| `config.template.toml` traÃ­a un `arl` de Deezer real | VacÃ­o, y se llena con `DEEZER_ARL` | No publicar una cuenta |
| Al apagar, se cortaba todo | Apagado ordenado: termina las peticiones y la descarga en curso vuelve a la cola | Nada queda a medias |

## Variables nuevas

| Variable | Por defecto | Para quÃ© |
| --- | --- | --- |
| `SANCHO_SOURCE` | `qobuz` | Fuente por defecto: `qobuz` o `deezer` |
| `SANCHO_WEB` | `on` | `off` apaga la web, `/api/proxy` y `/api/index` |
| `SANCHO_API_KEY` | vacÃ­a | Si estÃ¡ puesta, todo `/api` y `/library` pide `Authorization: Bearer <clave>`. **La web no la envÃ­a**: con clave, usar `SANCHO_WEB=off` |
| `DEEZER_ARL` | vacÃ­a | Cookie `arl` de una cuenta de Deezer |

## Mapa del cÃ³digo

Solo hace falta leer lo que dice **leer**. Lo marcado como generado lo crea `sqlc` a partir de los `.sql`, y GitHub lo muestra colapsado (`.gitattributes`).

```
server/
â”œâ”€â”€ cmd/sancho/main.go                arranque: arma los servicios, la cola y el apagado ordenado      leer
â”œâ”€â”€ internal/
â”‚   â”œâ”€â”€ config/config.go              lee y valida las variables de entorno                          leer
â”‚   â”œâ”€â”€ redact/                       borra claves de cualquier texto antes de mostrarlo o guardarlo  leer
â”‚   â”œâ”€â”€ apierr/                       cÃ³digos de error de la API y su estado HTTP                     leer
â”‚   â”œâ”€â”€ api/
â”‚   â”‚   â”œâ”€â”€ routes.go                 todas las rutas: las viejas y /api/v1                           leer
â”‚   â”‚   â”œâ”€â”€ middleware/apikey.go      revisa la clave de la API                                       leer
â”‚   â”‚   â””â”€â”€ controller/
â”‚   â”‚       â”œâ”€â”€ music.go â€¦            rutas viejas (solo pequeÃ±os cambios)                            leer
â”‚   â”‚       â”œâ”€â”€ v1.go                 /api/v1: salud, cuentas, bÃºsqueda
â”‚   â”‚       â”œâ”€â”€ downloads_v1.go       /api/v1: descargas, cola, biblioteca                (PR 2)
â”‚   â”‚       â”œâ”€â”€ tracks_v1.go          /api/v1: calidad, revisiÃ³n y mejoras                (PR 3)
â”‚   â”‚       â””â”€â”€ openapi.yaml          documentaciÃ³n de la API, servida en /api/v1/openapi.yaml
â”‚   â”œâ”€â”€ model/v1.go                   formas de las respuestas de /api/v1
â”‚   â”œâ”€â”€ service/
â”‚   â”‚   â”œâ”€â”€ rip.go, ripconfig.go      ejecuta `rip` con una config temporal y lee sus errores
â”‚   â”‚   â”œâ”€â”€ account.go                estado de cada cuenta: puede descargar, plan, calidad mÃ¡xima
â”‚   â”‚   â”œâ”€â”€ credentials.go            guarda y prueba claves nuevas (credentials.json, permiso 600)
â”‚   â”‚   â”œâ”€â”€ search.go                 bÃºsqueda en Qobuz o Deezer
â”‚   â”‚   â”œâ”€â”€ streamrip.go              puente entre las rutas viejas y lo nuevo
â”‚   â”‚   â”œâ”€â”€ queue.go, worker.go       cola persistente y el Ãºnico worker que descarga     (PR 2)
â”‚   â”‚   â”œâ”€â”€ link.go, library_v1.go    enlazar canciones que ya existen y revisar listas   (PR 2)
â”‚   â”‚   â”œâ”€â”€ quality*.go, scan.go      calidad de cada archivo y revisiÃ³n de la biblioteca (PR 3)
â”‚   â”‚   â””â”€â”€ upgrade.go, swap.go       cambio seguro por una versiÃ³n mejor                 (PR 3)
â”‚   â””â”€â”€ repository/                   generado por sqlc                                   no leer
â”œâ”€â”€ database/queries/*.sql            consultas de las tablas nuevas                                  leer
â””â”€â”€ migrations/0008, 0009             solo agregan tablas, Ã­ndices y un trigger                       leer
```

Los archivos `*_test.go` son las pruebas. Corren solas en cada PR (`.github/workflows/test.yml`: `go vet` y `go test`).

## PR 1: base de la API

```mermaid
flowchart LR
    C[Cliente: web o HomeOS] -->|/api/...| R[routes.go]
    R -->|clave| K[apikey.go]
    R --> V[v1.go]
    R --> M[music.go legacy]
    V --> A[account.go]
    V --> S[search.go]
    M --> S
    A --> RIP[rip.go]
    S --> RIP
    RIP -->|config temporal| CFG[ripconfig.go]
    RIP -->|errores| E[apierr + redact]
```

| Ruta | QuÃ© hace |
| --- | --- |
| `GET /api/v1/health` | Responde siempre, sin clave |
| `GET /api/v1/openapi.yaml` | La documentaciÃ³n completa |
| `GET /api/v1/accounts` | Por fuente: `can_download`, plan, calidad mÃ¡xima y estado. `unavailable` quiere decir que el servicio no respondiÃ³, no que la clave estÃ© mal |
| `PUT /api/v1/accounts/{source}/credentials` | Cambia la clave sin reiniciar. Primero la prueba y solo la guarda si funciona |
| `DELETE /api/v1/accounts/{source}/credentials` | Vuelve a la clave del entorno |
| `GET /api/v1/search?q=` | Busca en la fuente por defecto o en `source=` |

Todos los errores de `/api/v1` tienen la forma `{"error":{"code":"no_subscription","message":"..."}}`.

## PR 2: cola y biblioteca

```mermaid
flowchart LR
    D[POST /api/v1/downloads<br/>o ruta vieja] --> Q[queue.go<br/>tabla download_job]
    Q -->|ya existe| L[link.go: enlace del usuario]
    Q -->|falta| W[worker.go: uno a la vez]
    W --> T[carpeta temporal .staging/id]
    T --> RIP[rip]
    RIP --> I[indexer: base y biblioteca]
    I --> L
```

- **Cola persistente** (`0008`, tabla `download_job`): cada descarga queda guardada. Un solo worker baja una a la vez en su propia carpeta temporal (`/sancho/.staging/<id>`). Si Sancho se reinicia, retoma lo pendiente.
- **Reintentos:** hasta 3 veces, esperando 30 s y luego 2 min. Si falla la cuenta (plan vencido, clave mala), la fuente se pausa en lugar de gastar intentos.
- **No descargar dos veces:** si la canciÃ³n ya estÃ¡ en la biblioteca, solo se crea el enlace del usuario, con el mismo formato de enlace que ya usaba `file_manager.go`.
- La ruta vieja de descarga usa esta misma cola. El id que devuelve es el id del trabajo, y `/api/downloads/:id/status` lo sigue leyendo igual.

| Ruta | QuÃ© hace |
| --- | --- |
| `POST /api/v1/downloads` | Encola una o varias canciones para un usuario. Dice quÃ© harÃ¡ con cada una: `download`, `link` o `noop` |
| `GET /api/v1/downloads` | Lista trabajos (filtros: `user`, `status`, `batch_id`) |
| `GET /api/v1/downloads/{id}` | Estado de un trabajo |
| `POST /api/v1/downloads/{id}/retry`, `DELETE /api/v1/downloads/{id}` | Reintentar o cancelar |
| `GET /api/v1/queue` | Resumen de la cola y fuentes pausadas |
| `POST /api/v1/library/check` | Por ISRC: `owned` (el usuario la tiene), `in_library` (la tiene otro), `queued` o `missing` |
| `GET /api/v1/users/{user}/tracks` | Canciones de un usuario, por pÃ¡ginas |

La migraciÃ³n `0008` solo agrega la tabla y sus Ã­ndices. Ya acepta la acciÃ³n `upgrade` que usa el PR 3, para que la migraciÃ³n no cambie despuÃ©s de aplicarse.

## PR 3: calidad de cada archivo

Cada canciÃ³n guarda su calidad (`0009`, tabla `track_quality`), leÃ­da de la cabecera del archivo:

| Nivel | QuÃ© es |
| --- | --- |
| 0 | Con pÃ©rdida, menos de 320 kbps |
| 1 | Con pÃ©rdida, 320 kbps (lo mÃ¡ximo de Deezer Premium) |
| 2 | FLAC 16 bits hasta 48 kHz (calidad de CD) |
| 3 | FLAC hasta 96 kHz |
| 4 | FLAC de mÃ¡s de 96 kHz |

- El nivel buscado es como mÃ­nimo 2 (sin pÃ©rdida). Un MP3 que bajÃ³ asÃ­ por el plan de la cuenta queda en estado `below`, para mejorarlo cuando haya una cuenta que dÃ© mÃ¡s.
- **Al arrancar** se leen las cabeceras de los archivos que todavÃ­a no tienen calidad. Solo lee: no mueve ni cambia nada.
- **Mejorar un archivo** (`upgrade.go`, `swap.go`): se baja la versiÃ³n nueva a la carpeta temporal y se revisa que sea la misma canciÃ³n (ISRC y duraciÃ³n) y que de verdad sea mejor. DespuÃ©s se cambia el archivo dejando el viejo como respaldo (`.sancho-old`) hasta que la base queda actualizada, en una sola transacciÃ³n. Si Sancho se corta a mitad, al arrancar deja todo como estaba. Los enlaces de los usuarios no cambian.

| Ruta | QuÃ© hace |
| --- | --- |
| `GET /api/v1/tracks` | Canciones con su calidad (filtros: `user`, `isrc`, `quality_status`) |
| `GET /api/v1/tracks/{id}` | Una canciÃ³n con su calidad |
| `POST /api/v1/tracks/scan`, `GET /api/v1/tracks/scan` | Revisa toda la biblioteca y muestra el avance |
| `POST /api/v1/tracks/{id}/upgrade` | Encola la mejora de una canciÃ³n |
| `POST /api/v1/upgrades` | Encola la mejora de todas las que estÃ©n en `below` |

La migraciÃ³n `0009` solo agrega la tabla, un Ã­ndice y un trigger que borra la fila cuando se borra su canciÃ³n.

## CÃ³mo probarlo a mano

Con el contenedor levantado (cambia `5400` si usas otro puerto):

```bash
K="Authorization: Bearer $SANCHO_API_KEY"   # si no usas clave, no pongas -H "$K"
curl http://localhost:5400/api/v1/health
curl -H "$K" http://localhost:5400/api/v1/accounts
curl -H "$K" "http://localhost:5400/api/v1/search?q=daft+punk&limit=3"
# PR 2: encolar una canciÃ³n (id e isrc salen de la bÃºsqueda) y ver la cola
curl -H "$K" -H "Content-Type: application/json" \
  -d '{"user":"andres","items":[{"id":"<id>","isrc":"<isrc>"}]}' http://localhost:5400/api/v1/downloads
curl -H "$K" http://localhost:5400/api/v1/queue
curl -H "$K" -H "Content-Type: application/json" \
  -d '{"user":"andres","isrcs":["<isrc>"]}' http://localhost:5400/api/v1/library/check
# PR 3: revisar la biblioteca y ver las canciones que se pueden mejorar
curl -H "$K" -X POST http://localhost:5400/api/v1/tracks/scan
curl -H "$K" http://localhost:5400/api/v1/tracks/scan
curl -H "$K" "http://localhost:5400/api/v1/tracks?quality_status=below"
```

Y en el navegador, la web de siempre en `http://localhost:5400`: buscar y descargar una canciÃ³n como antes.

## Antes de actualizar un Sancho en uso

1. **Respaldar la base.** Es lo Ãºnico que cambia de forma: las migraciones agregan tablas, y una imagen vieja no arranca con una base nueva. Copia en caliente, sin parar Sancho:

   ```bash
   sqlite3 /ruta/a/data/database.sancho ".backup '/ruta/respaldo/database-$(date +%F).sancho'"
   ```

2. **Respaldar la mÃºsica (recomendado).** Sancho no borra ni mueve archivos al actualizar; solo los lee para saber su calidad. Aun asÃ­, una copia de la carpeta de mÃºsica protege tambiÃ©n a Jellyfin, que lee la misma carpeta:

   ```bash
   rsync -a /ruta/a/music/ /ruta/respaldo/music/
   ```

3. **Anotar la imagen actual** (`docker inspect sancho --format '{{.Image}}'`) para poder volver.
4. **No descargar con dos Sanchos a la vez** con la misma cuenta.

## Logs: cÃ³mo saber si algo fallÃ³

```bash
docker logs -f sancho                       # todo
docker logs sancho 2>&1 | grep "rip failed" # descargas o bÃºsquedas que fallaron, con su cÃ³digo
docker logs sancho 2>&1 | grep -i error     # cualquier otro error, incluido el de migraciones al arrancar
```

Las claves nunca salen en los logs: `redact` las borra antes. AdemÃ¡s:

- `GET /api/v1/accounts` muestra si la cuenta dejÃ³ de servir (plan vencido, clave mala o servicio caÃ­do).
- Desde el PR 2, `GET /api/v1/downloads?status=failed` lista las descargas fallidas con su error.

## CÃ³mo volver atrÃ¡s

1. Parar el contenedor nuevo.
2. Restaurar la base del paso 1 (la imagen vieja no reconoce las migraciones nuevas y no arranca con la base nueva).
3. Levantar la imagen anotada en el paso 3.

La mÃºsica no hace falta restaurarla, salvo que se haya usado la mejora de calidad del PR 3.
