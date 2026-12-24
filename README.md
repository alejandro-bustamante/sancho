# Sancho

**Sancho** es un wrapper para [streamrip](https://github.com/nathom/streamrip) que permite **descargar y gestionar música para múltiples usuarios** desde una interfaz web moderna.  
Cada usuario tiene su propia carpeta con _symlinks_ hacia una carpeta global, evitando duplicados y optimizando el uso de espacio.

---

## ✨ Características

- 🎵 **Descarga de música** desde múltiples fuentes usando _streamrip_.
- 👥 **Soporte multiusuario** con carpetas personales y enlaces simbólicos a la biblioteca global.
- 📁 **Evita duplicados** mediante un sistema de enlaces simbólicos.
- 🌐 **Interfaz web SPA** construida con **Svelte + SvelteKit**.
- ⚡ **Backend en Go** usando **Gin**, **golang-migrate** y **sqlc**.
- 🗄️ **Base de datos SQLite** ligera y sin dependencias externas.
- 🐳 **Despliegue en Docker** con un solo contenedor.
- 🔒 Control de acceso por usuario.

---

## 📦 Requisitos

- [Docker](https://www.docker.com/)
- (Opcional para desarrollo) [Go](https://go.dev/) >= 1.22
- (Opcional para desarrollo) [Node.js](https://nodejs.org/) >= 20 y [pnpm](https://pnpm.io/)

---

## 🚀 Instalación

### Ejecutar Sancho con Docker

```bash
#!/bin/bash
docker run -d -p 5400:5400 \
  --name=sancho \
  --volume /folder/to/config:/data \
  --volume /folder/to/libraries:/sancho \
  --env QOBUZ_PASSWORD_OR_TOKEN="your_qobuz_token" \
  --env QOBUZ_USER_ID="qobuz_app_id" \
  --restart=unless-stopped \
  alebdc/sancho:latest
```

### Servicio por API

Sancho también se puede usar solo como servicio de API (`/api/v1`). La web queda como **legacy**: sigue encendida por defecto y no recibe funciones nuevas. La documentación está en `GET /api/v1/openapi.yaml`.

| Variable | Para qué |
| --- | --- |
| `SANCHO_API_KEY` | Si está puesta, todo `/api` y `/library` exige `Authorization: Bearer <clave>` (o `X-API-Key`), salvo `GET /api/v1/health`. Sin ella todo queda abierto, como antes. Cambiar credenciales por API exige tenerla. La web legacy no envía la clave: con clave puesta, usar `SANCHO_WEB=off` |
| `SANCHO_SOURCE` | Fuente por defecto: `qobuz` (por defecto) o `deezer`. Un valor inválido impide arrancar |
| `SANCHO_WEB` | `off` apaga la web, `/api/proxy` y `/api/index`. Cualquier ruta desconocida da 404 JSON |
| `QOBUZ_PASSWORD_OR_TOKEN`, `QOBUZ_USER_ID`, `QOBUZ_APP_ID`, `QOBUZ_SECRETS` | Credenciales de Qobuz (`QOBUZ_SECRETS` separados por coma) |
| `DEEZER_ARL` | Cookie `arl` de una cuenta de Deezer con plan que incluya FLAC |

```bash
curl -H "Authorization: Bearer $SANCHO_API_KEY" "http://localhost:5400/api/v1/search?q=queen&limit=5"
curl -H "Authorization: Bearer $SANCHO_API_KEY" http://localhost:5400/api/v1/accounts
```

Los errores de `/api/v1` tienen siempre la forma `{"error":{"code":"no_subscription","message":"..."}}`.

**Estado y cambio de claves.** `GET /api/v1/accounts` dice, por fuente, si la cuenta puede buscar y descargar (`can_download`), el plan y de dónde vienen las claves (`credentials_source`: `saved`, `env` o `none`). `unavailable` quiere decir que el servicio no respondió, no que la clave esté mal. Para cambiar una clave sin reiniciar:

```bash
curl -X PUT -H "Authorization: Bearer $SANCHO_API_KEY" -H "Content-Type: application/json" \
  -d '{"user_id":"...","token":"..."}' http://localhost:5400/api/v1/accounts/qobuz/credentials
```

La clave nueva se prueba primero y solo se guarda si la cuenta puede descargar; si no, queda la anterior. `DELETE` borra la guardada y vuelve a la del entorno. Las claves guardadas tienen prioridad sobre las del entorno y viven en `credentials.json`, junto a la base de datos (`/data` en Docker), con permiso 600. **Están en texto plano**, porque Sancho necesita leerlas para dárselas a `rip`; protege esa carpeta. Nunca se devuelven por la API ni se escriben en los logs.
