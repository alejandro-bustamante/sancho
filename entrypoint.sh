#!/bin/sh
set -e

CONFIG_DIR="/root/.config/streamrip"
CONFIG_FILE="$CONFIG_DIR/config.toml"
TEMPLATE_FILE="$CONFIG_DIR/config.template.toml"

echo "Configurando streamrip con variables de entorno..."

# Verificar que el template existe
if [ ! -f "$TEMPLATE_FILE" ]; then
    echo "Error: Template de configuración no encontrado en $TEMPLATE_FILE"
    exit 1
fi

# Copiar el template al archivo final
cp "$TEMPLATE_FILE" "$CONFIG_FILE"
chmod 600 "$CONFIG_FILE"

# Escapa un valor para ponerlo dentro de un string TOML ("...") y como
# reemplazo de sed con delimitador |: primero \ y ", luego \, | y &.
esc() {
    printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' | sed -e 's/[\\|&]/\\&/g'
}

# QOBUZ PASSWORD
if [ -n "$QOBUZ_PASSWORD_OR_TOKEN" ]; then
    echo "Configurando token de Qobuz..."
    VALUE=$(esc "$QOBUZ_PASSWORD_OR_TOKEN")
    sed -i "s|password_or_token = \".*\"|password_or_token = \"$VALUE\"|g" "$CONFIG_FILE"
else
    echo "Advertencia: QOBUZ_PASSWORD_OR_TOKEN no está configurado"
fi

# QOBUZ USER_ID
if [ -n "$QOBUZ_USER_ID" ]; then
    echo "Configurando User ID de Qobuz..."
    VALUE=$(esc "$QOBUZ_USER_ID")
    sed -i "s|email_or_userid = \".*\"|email_or_userid = \"$VALUE\"|g" "$CONFIG_FILE"
else
    echo "Advertencia: QOBUZ_USER_ID no está configurado"
fi

# QOBUZ APP_ID
if [ -n "$QOBUZ_APP_ID" ]; then
    echo "Configurando App ID de Qobuz..."
    VALUE=$(esc "$QOBUZ_APP_ID")
    sed -i "s|app_id = \".*\"|app_id = \"$VALUE\"|g" "$CONFIG_FILE"
else
    echo "Advertencia: QOBUZ_APP_ID no está configurado"
fi

# QOBUZ SECRETS
if [ -n "$QOBUZ_SECRETS" ]; then
    echo "Configurando secrets de Qobuz..."
    # Escapa cada valor y reemplaza comas por "," para formar el array de strings TOML
    FORMATTED_SECRETS=$(esc "$QOBUZ_SECRETS" | sed 's/,/","/g')
    sed -i "s|secrets = \[.*\]|secrets = [\"$FORMATTED_SECRETS\"]|g" "$CONFIG_FILE"
else
    echo "Advertencia: QOBUZ_SECRETS no está configurado"
fi

# DEEZER ARL
if [ -n "$DEEZER_ARL" ]; then
    echo "Configurando arl de Deezer..."
    VALUE=$(esc "$DEEZER_ARL")
    sed -i "s|^arl = \".*\"|arl = \"$VALUE\"|g" "$CONFIG_FILE"
else
    echo "Advertencia: DEEZER_ARL no está configurado"
fi


echo "Configuración completada. Iniciando sancho..."

# Ejecutar el comando principal (sancho) con todos los argumentos pasados
exec sancho "$@"
