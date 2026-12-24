# Sancho como servicio de API (`/api/v1`)

Este documento explica qué agrega la API v1, cómo convive con la web de siempre, dónde está cada parte del código y cómo actualizar un Sancho en uso sin perder nada.

Los cambios llegan en 3 PRs encadenados. Cada uno agrega su sección a este documento:

| PR | Qué agrega | Migración |
| --- | --- | --- |
| 1. Base de la API | Cuentas y estado del plan, cambio de claves, errores claros, búsqueda en Qobuz o Deezer, clave de la API | Ninguna |
| 2. Cola y biblioteca | Cola de descargas que sobrevive a reinicios, revisar qué canciones faltan, canciones por usuario | `0008` (tabla nueva) |
| 3. Calidad | Calidad de cada archivo, revisión de la biblioteca, cambio seguro por una versión mejor | `0009` (tabla nueva) |

## Qué sigue igual y qué cambia

**La web de siempre sigue funcionando** (es la parte *legacy*). Con la configuración por defecto (`SANCHO_WEB=on` y sin `SANCHO_API_KEY`):

- La web se sirve igual, en las mismas rutas.
- Las rutas viejas (`/api/search`, `/api/downloads`, `/api/downloads/:id/status`, `/api/tracks`, `/api/users/...`) responden con la misma forma. Solo suman un campo `code` cuando hay error, para saber qué pasó.
- No hace falta ninguna clave nueva.

**Lo nuevo vive aparte**, bajo `/api/v1`, con sus propios archivos (`*_v1.go`, `v1.go`). La web no usa esas rutas.

**Lo que sí cambia por dentro**, aunque la web no lo note:

| Antes | Ahora | Por qué |
| --- | --- | --- |
| Si `rip` fallaba, el error llegaba vacío (solo se leía stderr) | Se lee también stdout y el error se explica (`no_subscription`, `invalid_credentials`, ...) | Era la causa de que la búsqueda "no funcionara" sin decir nada |
| Las descargas corrían en paralelo y su estado vivía en memoria | Desde el PR 2, pasan por la cola: una a la vez, guardadas en la base | Un reinicio ya no pierde descargas, y no se pide lo mismo dos veces a la cuenta |
| El campo `quality` de la ruta vieja de descarga se usaba tal cual | Se acepta pero se ignora: siempre se pide FLAC (nivel 2), lo que la web siempre pidió | Evita que otro cliente cambie la calidad sin querer |
| Las claves de Qobuz iban en el archivo de config | Se arma una config temporal para cada ejecución de `rip` y se borra después | Las claves nunca aparecen en la línea de comandos ni en los logs |
| `config.template.toml` traía un `arl` de Deezer real | Vacío, y se llena con `DEEZER_ARL` | No publicar una cuenta |
| Al apagar, se cortaba todo | Apagado ordenado: termina las peticiones y la descarga en curso vuelve a la cola | Nada queda a medias |

## Variables nuevas

| Variable | Por defecto | Para qué |
| --- | --- | --- |
| `SANCHO_SOURCE` | `qobuz` | Fuente por defecto: `qobuz` o `deezer` |
| `SANCHO_WEB` | `on` | `off` apaga la web, `/api/proxy` y `/api/index` |
| `SANCHO_API_KEY` | vacía | Si está puesta, todo `/api` y `/library` pide `Authorization: Bearer <clave>`. **La web no la envía**: con clave, usar `SANCHO_WEB=off` |
| `DEEZER_ARL` | vacía | Cookie `arl` de una cuenta de Deezer |

## Mapa del código

Solo hace falta leer lo que dice **leer**. Lo marcado como generado lo crea `sqlc` a partir de los `.sql`, y GitHub lo muestra colapsado (`.gitattributes`).

```
server/
├── cmd/sancho/main.go                arranque: arma los servicios, la cola y el apagado ordenado      leer
├── internal/
│   ├── config/config.go              lee y valida las variables de entorno                          leer
│   ├── redact/                       borra claves de cualquier texto antes de mostrarlo o guardarlo  leer
│   ├── apierr/                       códigos de error de la API y su estado HTTP                     leer
│   ├── api/
│   │   ├── routes.go                 todas las rutas: las viejas y /api/v1                           leer
│   │   ├── middleware/apikey.go      revisa la clave de la API                                       leer
│   │   └── controller/
│   │       ├── music.go …            rutas viejas (solo pequeños cambios)                            leer
│   │       ├── v1.go                 /api/v1: salud, cuentas, búsqueda
│   │       ├── downloads_v1.go       /api/v1: descargas, cola, biblioteca                (PR 2)
│   │       ├── tracks_v1.go          /api/v1: calidad, revisión y mejoras                (PR 3)
│   │       └── openapi.yaml          documentación de la API, servida en /api/v1/openapi.yaml
│   ├── model/v1.go                   formas de las respuestas de /api/v1
│   ├── service/
│   │   ├── rip.go, ripconfig.go      ejecuta `rip` con una config temporal y lee sus errores
│   │   ├── account.go                estado de cada cuenta: puede descargar, plan, calidad máxima
│   │   ├── credentials.go            guarda y prueba claves nuevas (credentials.json, permiso 600)
│   │   ├── search.go                 búsqueda en Qobuz o Deezer
│   │   ├── streamrip.go              puente entre las rutas viejas y lo nuevo
│   │   ├── queue.go, worker.go       cola persistente y el único worker que descarga     (PR 2)
│   │   ├── link.go, library_v1.go    enlazar canciones que ya existen y revisar listas   (PR 2)
│   │   ├── quality*.go, scan.go      calidad de cada archivo y revisión de la biblioteca (PR 3)
│   │   └── upgrade.go, swap.go       cambio seguro por una versión mejor                 (PR 3)
│   └── repository/                   generado por sqlc                                   no leer
├── database/queries/*.sql            consultas de las tablas nuevas                                  leer
└── migrations/0008, 0009             solo agregan tablas, índices y un trigger                       leer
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

| Ruta | Qué hace |
| --- | --- |
| `GET /api/v1/health` | Responde siempre, sin clave |
| `GET /api/v1/openapi.yaml` | La documentación completa |
| `GET /api/v1/accounts` | Por fuente: `can_download`, plan, calidad máxima y estado. `unavailable` quiere decir que el servicio no respondió, no que la clave esté mal |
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
- **No descargar dos veces:** si la canción ya está en la biblioteca, solo se crea el enlace del usuario, con el mismo formato de enlace que ya usaba `file_manager.go`.
- La ruta vieja de descarga usa esta misma cola. El id que devuelve es el id del trabajo, y `/api/downloads/:id/status` lo sigue leyendo igual.

| Ruta | Qué hace |
| --- | --- |
| `POST /api/v1/downloads` | Encola una o varias canciones para un usuario. Dice qué hará con cada una: `download`, `link` o `noop` |
| `GET /api/v1/downloads` | Lista trabajos (filtros: `user`, `status`, `batch_id`) |
| `GET /api/v1/downloads/{id}` | Estado de un trabajo |
| `POST /api/v1/downloads/{id}/retry`, `DELETE /api/v1/downloads/{id}` | Reintentar o cancelar |
| `GET /api/v1/queue` | Resumen de la cola y fuentes pausadas |
| `POST /api/v1/library/check` | Por ISRC: `owned` (el usuario la tiene), `in_library` (la tiene otro), `queued` o `missing` |
| `GET /api/v1/users/{user}/tracks` | Canciones de un usuario, por páginas |

La migración `0008` solo agrega la tabla y sus índices. Ya acepta la acción `upgrade` que usa el PR 3, para que la migración no cambie después de aplicarse.

## Cómo probarlo a mano

Con el contenedor levantado (cambia `5400` si usas otro puerto):

```bash
K="Authorization: Bearer $SANCHO_API_KEY"   # si no usas clave, no pongas -H "$K"
curl http://localhost:5400/api/v1/health
curl -H "$K" http://localhost:5400/api/v1/accounts
curl -H "$K" "http://localhost:5400/api/v1/search?q=daft+punk&limit=3"
# PR 2: encolar una canción (id e isrc salen de la búsqueda) y ver la cola
curl -H "$K" -H "Content-Type: application/json" \
  -d '{"user":"andres","items":[{"id":"<id>","isrc":"<isrc>"}]}' http://localhost:5400/api/v1/downloads
curl -H "$K" http://localhost:5400/api/v1/queue
curl -H "$K" -H "Content-Type: application/json" \
  -d '{"user":"andres","isrcs":["<isrc>"]}' http://localhost:5400/api/v1/library/check
```

Y en el navegador, la web de siempre en `http://localhost:5400`: buscar y descargar una canción como antes.

## Antes de actualizar un Sancho en uso

1. **Respaldar la base.** Es lo único que cambia de forma: las migraciones agregan tablas, y una imagen vieja no arranca con una base nueva. Copia en caliente, sin parar Sancho:

   ```bash
   sqlite3 /ruta/a/data/database.sancho ".backup '/ruta/respaldo/database-$(date +%F).sancho'"
   ```

2. **Respaldar la música (recomendado).** Sancho no borra ni mueve archivos al actualizar; solo los lee para saber su calidad. Aun así, una copia de la carpeta de música protege también a Jellyfin, que lee la misma carpeta:

   ```bash
   rsync -a /ruta/a/music/ /ruta/respaldo/music/
   ```

3. **Anotar la imagen actual** (`docker inspect sancho --format '{{.Image}}'`) para poder volver.
4. **No descargar con dos Sanchos a la vez** con la misma cuenta.

## Logs: cómo saber si algo falló

```bash
docker logs -f sancho                       # todo
docker logs sancho 2>&1 | grep "rip failed" # descargas o búsquedas que fallaron, con su código
docker logs sancho 2>&1 | grep -i error     # cualquier otro error, incluido el de migraciones al arrancar
```

Las claves nunca salen en los logs: `redact` las borra antes. Además:

- `GET /api/v1/accounts` muestra si la cuenta dejó de servir (plan vencido, clave mala o servicio caído).
- Desde el PR 2, `GET /api/v1/downloads?status=failed` lista las descargas fallidas con su error.

## Cómo volver atrás

1. Parar el contenedor nuevo.
2. Restaurar la base del paso 1 (la imagen vieja no reconoce las migraciones nuevas y no arranca con la base nueva).
3. Levantar la imagen anotada en el paso 3.

La música no hace falta restaurarla, salvo que se haya usado la mejora de calidad del PR 3.
