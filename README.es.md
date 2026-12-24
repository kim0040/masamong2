# Masamong 2
[English](README.md) | [한국어](README.ko.md) | [日本語](README.ja.md) | [简体中文](README.zh-Hans.md) | **Español**

![Licencia: MIT](https://img.shields.io/badge/Licencia-MIT-blue) ![Plataformas compatibles: macOS · Windows · Linux · FreeBSD](https://img.shields.io/badge/Plataformas%20compatibles-macOS%20%7C%20Windows%20%7C%20Linux%20%7C%20FreeBSD-lightgrey) ![Bot de Discord](https://img.shields.io/badge/Discord-bot%20de%20Discord-5865F2)

![Masamong](assets/brand/deploy/readme-banner-es.png)

**Masamong es un bot de IA que convive en el servidor de Discord de tus amigos.** Recuerda lo que se dijo en la sala y responde a preguntas como «¿dónde decidimos ir de acampada?» como lo haría un amigo, y consulta el tiempo, las cotizaciones de acciones, los tipos de cambio, los sitios donde comer y las noticias en mitad de una conversación. Se configura en una consola web (la página de ajustes) que solo se abre en tu propio ordenador.

En resumen:

- **Habla como un amigo** — una personalidad y reglas de respuesta para cada sala
- **Recuerda la sala** — mensajes de Discord en vivo y chats de KakaoTalk importados; cada sala busca solo en su propia memoria
- **Consulta cosas** — tiempo, avisos y terremotos (Corea), bolsa, tipos de cambio, búsqueda web, lugares, imágenes, encuestas, resúmenes
- **Ayudantes personales** — recordatorios, una predicción de la suerte cada mañana por MD, suscripciones a avisos escolares (universidades coreanas)
- **Controla los costos** — un presupuesto mensual y límites por herramienta y por persona
- **Se ejecuta en tu máquina** — instalas tu propia copia y usas tus propias claves de API (las contraseñas de los servicios de IA); la consola solo se abre en `127.0.0.1` y el modo de práctica te deja explorar gratis

![Inicio: estado del servicio, Discord, base de datos, modelo y memoria, gasto de este mes](docs/images/readme/es/home.png)

Versión: `1.12.2`

**Contenido**: [Qué necesitas](#qué-necesitas) · [Primeros pasos](#primeros-pasos) · [Si algo no funciona](#si-algo-no-funciona) · [Qué hace](#qué-hace) · [Capturas de pantalla](#capturas-de-pantalla) · [Usar el bot en Discord](#usar-el-bot-en-discord) · [Costos y servicios externos](#costos-y-servicios-externos) · [Actualizar y desinstalar](#actualizar-y-desinstalar) · [Documentación](#documentación) · [Para desarrolladores](#para-desarrolladores) · [Instalar con IA](#instalar-con-un-agente-de-ia) · [Licencia](#licencia) · [Aviso legal](#aviso-legal)

## Qué necesitas

- **Un ordenador que se quede encendido.** El bot solo responde mientras este ordenador está encendido y sin suspender. Basta con un PC de casa, un Mac, un servidor Linux pequeño o una Raspberry Pi (2 o posterior, o Zero 2 W): 1 núcleo, 512 MB de memoria, 1 GB de disco.
- **Un servidor de Discord al que puedas añadir un bot.** Es tuyo, o tienes en él el permiso Gestionar servidor.
- **Una clave de IA con unos pocos dólares.** OpenRouter es la opción más fácil: una sola clave lo hace todo. Se paga por adelantado; la recarga mínima es de 5 dólares (unos 5,80 con tarjeta, antes de impuestos). Una respuesta suele costar menos de un centavo, y el bot se detiene al llegar a tu presupuesto mensual (10 dólares si no lo cambias).

Masamong en sí es gratis. Para echar un vistazo primero, el modo de práctica no necesita clave ni Discord.

## Primeros pasos

### Instalación rápida

Sigue la parte del equipo que va a ejecutar el bot. No necesitas Git, ni Go, ni permisos de administrador.

#### Windows 10 u 11

1. Pulsa la tecla Windows, escribe `powershell` y pulsa Intro. (No el Símbolo del sistema: la línea de abajo no funciona allí).
2. Copia esta línea, haz clic derecho en la ventana para pegarla y pulsa Intro.

   ```powershell
   irm https://raw.githubusercontent.com/kim0040/masamong2/main/install.ps1 | iex
   ```

3. Espera un minuto o dos. La página de configuración se abre en tu navegador. Si no se abre, escribe `masamong open` en la misma ventana.

¿Prefieres no escribir? Descarga [masamong_windows_amd64.zip](https://github.com/kim0040/masamong2/releases/latest/download/masamong_windows_amd64.zip) (para un ordenador con procesador ARM, `masamong_windows_arm64.zip` desde la página de [Releases](https://github.com/kim0040/masamong2/releases/latest)), haz clic derecho sobre el archivo, elige **Extraer todo**, abre la carpeta nueva y la que hay dentro, y haz doble clic en **Install Masamong**. Como el archivo viene de internet, Windows puede preguntar antes: en «Abrir archivo - Advertencia de seguridad» pulsa **Ejecutar**; en «Windows protegió su PC» pulsa **Más información** y después **Ejecutar de todas formas**.

¿No se instaló nada porque Windows o un antivirus lo impidieron? Mira [Windows blocks Masamong](https://github.com/kim0040/masamong2/wiki/Troubleshooting#windows-blocks-masamong) (en inglés).

#### Mac (macOS 13 o posterior)

1. Pulsa Comando+Espacio, escribe `terminal` y pulsa Retorno. Se abre una ventana para escribir comandos.
2. Copia esta línea, pégala con Comando+V y pulsa Retorno.

   ```bash
   curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh
   ```

3. La página de configuración se abre en tu navegador. Si no se abre, escribe `~/.local/bin/masamong open` (en una ventana nueva basta con `masamong open`).

#### Linux con escritorio, FreeBSD

1. Abre una terminal.
2. Pega esta línea y pulsa Intro. No pongas `sudo` delante.

   ```bash
   curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh
   ```

3. La página de configuración se abre en tu navegador. Si no se abre, escribe `~/.local/bin/masamong open` (en una ventana nueva basta con `masamong open`).

Si en Debian, Ubuntu o Raspberry Pi OS falta `curl`, ejecuta antes `sudo apt install curl` (en FreeBSD, como root: `pkg install curl`).

#### Un servidor o una Raspberry Pi sin pantalla

1. Inicia sesión en el servidor directamente con el usuario que va a ejecutar el bot (`ssh user@server`), no con `su` ni `sudo -i`.
2. Ejecuta allí estas tres líneas:

   ```bash
   curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh
   ~/.local/bin/masamong start
   ~/.local/bin/masamong autostart on
   ```

   Instalan Masamong, inician el servicio del bot y hacen que arranque con el servidor y siga en marcha cuando cierras la sesión. Si la última línea muestra otro comando, ejecútalo también: algunos sistemas reservan este ajuste al administrador, y uno sin systemd necesita una línea en `crontab -e`.

3. Instala Masamong también en tu propio ordenador, sin abrir la página de configuración. En macOS o Linux:

   ```bash
   curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh -s -- --no-open
   ```

   En Windows, en PowerShell:

   ```powershell
   $env:MASAMONG_NO_BROWSER = '1'
   irm https://raw.githubusercontent.com/kim0040/masamong2/main/install.ps1 | iex
   ```

4. Cierra esa ventana, abre una nueva y escribe esto, poniendo en lugar de `user@server` lo que escribes después de `ssh`:

   ```bash
   masamong connect user@server
   ```

   La consola del servidor se abre en tu navegador, con la sesión ya iniciada. Puede que SSH te pida la contraseña dos veces. Haz allí la primera configuración.

5. Cuando termines, pulsa Ctrl+C. El bot sigue funcionando en el servidor y no hay que abrir ningún puerto.

Archivos de clave SSH, cómo abrir la consola solo con `ssh` y los mensajes de error: [wiki › Admin console](https://github.com/kim0040/masamong2/wiki/Admin-Console) (en inglés).

---

Si la línea no puede descargar (algunas redes bloquean los archivos de script de GitHub), descarga el archivo para tu sistema desde la página de [Releases](https://github.com/kim0040/masamong2/releases/latest) y ejecuta el instalador que lleva dentro, como explica [wiki › Instalación](https://github.com/kim0040/masamong2/wiki/Installation) (en inglés).

La línea descarga la versión publicada para tu sistema y tu procesador, la comprueba con el `SHA256SUMS` de esa versión y la instala en tu carpeta de usuario. En macOS, Linux y FreeBSD, si la carpeta de los programas no está en el PATH (la lista de carpetas donde se buscan los comandos), añade además una línea a tu perfil de la shell. Volver a ejecutar la línea actualiza Masamong. Las opciones, como elegir una versión, están en [wiki › Instalación](https://github.com/kim0040/masamong2/wiki/Installation#install-options) (en inglés).

### Primera configuración

La página de configuración forma parte de la consola y se abre sin contraseña ni cuenta. Tiene cinco pasos:

1. **Lo básico**: el idioma en el que responde el bot. Lo demás puede quedarse como está.
2. **Clave de IA**: [crea una clave y añade crédito](https://github.com/kim0040/masamong2/wiki/Quick-Start#get-an-ai-key) (en inglés) y pégala en la página. Con la clave de otra empresa que no sea OpenRouter, pulsa además **Usar los modelos recomendados de …** y **Usar estos modelos**.
3. **Discord**: [crea el bot](https://github.com/kim0040/masamong2/wiki/Connecting-Discord#1-make-the-bot) (en inglés), activa **Message Content Intent**, pega el token del bot (su contraseña larga) e invítalo a tu servidor.
4. **Primera sala**: el canal, cuándo responde allí el bot y a qué nombres atiende.
5. **Saludar al bot**: llama al bot en Discord. La página muestra cuándo ha respondido y, si no, por qué.

Para echar un vistazo primero, pulsa **Probar el modo práctica** en la primera pantalla: datos de ejemplo, sin clave, sin Discord y sin costo.

### Salúdalo

En el canal que elegiste, escribe `@`, elige el bot de la lista y saluda.

El bot solo responde mientras el ordenador está encendido y sin suspender. Para que vuelva a arrancar después de un reinicio, activa **Iniciar cuando inicie sesión** en la última página de la configuración (en un servidor: **Iniciar con el servidor**), o ejecuta `masamong autostart on`.

Para volver a abrir la consola, abre Masamong desde el menú Inicio (Windows), el menú de aplicaciones (Linux) o la carpeta Aplicaciones de tu carpeta personal (Mac), usa su icono junto al reloj o en la barra de menús, o escribe `masamong open`. Con un servidor, escribe `masamong connect user@server` en tu propio ordenador.

### Si algo no funciona

- **No se encuentra `masamong`:** abre una terminal nueva o usa la ruta completa: `~/.local/bin/masamong open` (Windows: `& "$env:LOCALAPPDATA\Programs\Masamong\masamong.exe" open`).
- **El bot no dice nada:** en la consola abre **Servidores y salas**, entra en tu sala y pulsa **¿Por qué no responde?**
- **La consola no se abre:** vuelve a ejecutar `masamong open` (con un servidor: `masamong connect user@server`).
- **Cualquier otra cosa:** ejecuta `masamong doctor` (una comprobación del estado), mira [Troubleshooting](https://github.com/kim0040/masamong2/wiki/Troubleshooting) (en inglés) y, si sigue igual, [abre una incidencia](https://github.com/kim0040/masamong2/issues/new/choose). No pongas nunca una clave ni un token en una incidencia.

> ¿Usas Claude Code, Codex u otro agente de programación? [Deja que instale Masamong](#instalar-con-un-agente-de-ia).

## Qué hace

- **Habla como un amigo**: cada sala recibe una personalidad (informal, formal o la tuya propia) y una regla de respuesta (cada mensaje / cuando lo llamen / solo comandos / desactivado). El coreano, el inglés, el japonés, el chino simplificado y el español vienen integrados.
- **Recuerda la sala**: los mensajes de Discord en vivo y los chats de KakaoTalk importados (CSV) se convierten en memoria. Cada sala busca **solo en la memoria asociada a ella**; las demás salas, servidores y MD nunca se mezclan. Lo que no está en la memoria no se inventa.
- **Herramientas**: tiempo (KMA en Corea, Open-Meteo en el resto del mundo), publicaciones automáticas de terremotos y avisos meteorológicos (Corea), cotizaciones de acciones, tipos de cambio, búsqueda web, lugares en Corea (Kakao Map), lectura de enlaces, imágenes, encuestas, resúmenes de canal, quién habló más. El bot las usa por su cuenta en la conversación, o tú usas comandos como `!clima Madrid` o `/clima`. Cuando una herramienta no tiene respuesta, el bot sigue hablando en lugar de mostrar una tarjeta de error.
- **Ayudantes personales**: recordatorios («recuérdame mañana a las 3», confirmados antes de programarse), una predicción de la suerte cada mañana por MD, suscripciones a avisos escolares (universidades coreanas). Las predicciones y los avisos necesitan, cada uno, el consentimiento de la persona, que puede retirarse y borrarse en cualquier momento.
- **Solo para Corea**: los avisos meteorológicos y terremotos (KMA), la búsqueda de lugares (Kakao Map) y los avisos escolares solo cubren Corea. Una instalación configurada en otro idioma y zona horaria empieza con los avisos meteorológicos y los avisos escolares desactivados; actívalos en **Herramientas → Interruptores de funciones**. El tiempo, la bolsa, los tipos de cambio y la búsqueda web funcionan en todas partes.
- **Intervención** (opcional): el bot puede intervenir en preguntas sin responder o en planes. Desactivada / solo registrar la decisión / hablar de verdad.
- **Control de costos**: presupuesto mensual, límites diarios por herramienta y por persona, un registro de costos por modelo. Se detiene al alcanzar el presupuesto.
- **Consola**: comprobaciones de estado, historial de conversaciones (por qué el bot respondió como lo hizo, paso a paso), registros, copia de seguridad y restauración, diagnósticos. Solo se abre en `127.0.0.1`; a un servidor remoto se llega por un túnel SSH.
- **Modo de práctica**: explora con datos de ejemplo, sin claves y sin costo.

## Capturas de pantalla

| Primera configuración | Inicio |
|---|---|
| ![Primera configuración: lo básico, clave de IA, Discord, primera sala, saludar al bot](docs/images/readme/es/setup.png) | ![Inicio: estado del servicio, Discord, base de datos, modelo y memoria, gasto de este mes](docs/images/readme/es/home.png) |
| **Laboratorio de respuestas** — pregunta con los ajustes de una sala y consulta la evidencia, el costo y el tiempo de respuesta | **Explorador de memoria** — busca lo que el bot recuerda, corrígelo o exclúyelo |
| ![Laboratorio de respuestas](docs/images/readme/es/lab.png) | ![Explorador de memoria](docs/images/readme/es/memory.png) |
| **Ajustes de sala** — cuándo responder, personalidad, reglas adicionales, probar antes de guardar | **Herramientas** — tiempo, alertas, bolsa, divisas, búsqueda, lugares: activación y límites |
| ![Ajustes de sala](docs/images/readme/es/room.png) | ![Herramientas](docs/images/readme/es/tools.png) |

Todas las capturas son del **modo de práctica** (un chat de ejemplo entre cuatro personas inventadas, con un modelo simulado sin conexión). No se muestra la conversación de ninguna persona real. Consulta las capturas de los demás idiomas en la [galería de capturas por idioma](docs/images/readme/README.md).

## Añadir memoria (opcional)

En **Bloques de memoria → Importar un chat de KakaoTalk**, sube el chat exportado (CSV). Tras revisar la vista previa y el tiempo y costo estimados, se indexa en segundo plano; después, asocia el bloque a una sala. Los mensajes de Discord se recuerdan desde que el bot se une, y se recuperan hasta 7 días de mensajes perdidos mientras estaba desconectado. Avisa a las personas de una sala antes de importar su conversación.

## Usar el bot en Discord

Háblale sin más, por ejemplo «¿va a llover en Seúl este fin de semana?» o «¿quién dijo que traería la tienda de campaña?» (según la regla de respuesta de la sala, puede que tengas que llamarlo con `@`).

Los comandos también funcionan. Los comandos con prefijo necesitan el Message Content Intent. Las palabras de prefijo siguen el idioma del bot (se muestra el español).

| Prefijo | Barra | Qué hace |
|---|---|---|
| `!clima Barcelona` | `/clima` | Tiempo actual y previsión de hasta 14 días (aproximada más allá de una semana) |
| `!alertas` | `/alertas` | Avisos meteorológicos, terremotos |
| `!cotizacion AAPL` | `/cotización` | Cotización de acciones |
| `!cambio yen 50000` | `/cambio` | Tipos de cambio: sin opciones, las monedas principales en la moneda de tu región; con `moneda` (código o nombre), su valor en tu moneda y en las principales; con `base`, las monedas principales valoradas en esa moneda (junto con `moneda`, las dos entre sí en los dos sentidos: `!cambio usd eur`); con un `importe`, lo convierte |
| `!buscar …` | `/búsqueda` | Búsqueda web |
| `!lugares Seongsu cafe` | `/lugares` | Encontrar lugares en Corea (Kakao Map) |
| `!imagen …` | `/imagen` | Dibujar una imagen |
| `!encuesta pregunta \| opción1, opción2` | `/encuesta` | Encuesta de Discord |
| `!resumen` | `/resumen` | Resumir la conversación reciente |
| `!ranking` | `/ranking` | Quién habló más en esta sala |
| `!recordar …` | `/recordar` | Fijar un recordatorio |
| `!fortuna` | `/fortuna` | La suerte de hoy |
| `!ayuda` | `/ayuda` | Comandos disponibles ahora mismo |

Lista completa y cómo cambiar los nombres: [wiki › Herramientas y límites](https://github.com/kim0040/masamong2/wiki/Tools-and-Limits).

## Costos y servicios externos

Masamong en sí, su base de datos (SQLite), la consola, las copias de seguridad, la búsqueda por palabras clave y el modo de práctica son **gratis**, sin suscripción. Solo pagas las **API externas que conectas**, directamente a esas empresas.

| Para qué | Servicio | Clave | Conviene saber |
|---|---|---|---|
| Chat, indexación de memoria, imágenes | OpenRouter, Gemini, OpenAI, Anthropic, CometAPI, NanoGPT y otros servicios compatibles con OpenAI | sí | Pago por uso. Gemini tiene una clave gratuita con límites diarios, pero Google usa las conversaciones del plan gratuito para mejorar sus productos. Con Anthropic hace falta una segunda clave para buscar en la memoria por significado y para las imágenes |
| Tiempo, avisos y terremotos en Corea | KMA (Korea Meteorological Administration) | sí (gratis) | Sin clave, el tiempo de Corea viene de Open-Meteo; los avisos y los terremotos necesitan la clave |
| Tiempo en el resto del mundo | Open-Meteo | no | La API gratuita es **solo para uso no comercial**; se requiere atribución (CC BY 4.0) |
| Lugares, búsqueda | Kakao | sí (cuota gratuita) | |
| Búsqueda web | Linkup, Tavily, Exa, Serper, Brave, TinyFish o Kakao | sí (basta con una) | Precio según el servicio; con algunos se puede empezar gratis ([Tools and limits](https://github.com/kim0040/masamong2/wiki/Tools-and-Limits)) |
| Cotizaciones de acciones | Finnhub | sí | **Uso personal**; compartir los datos con otros requiere la aprobación de Finnhub |
| Tipos de cambio | ExchangeRate-API | opcional | Funciona sin clave. **No se permite redistribuir** los datos |
| Lectura de enlaces | Jina Reader | no | Desactivada por defecto; envía el enlace a un servicio externo |

Una respuesta suele costar menos de un centavo. Lo que sume un mes depende de cuánto hable la gente y de las búsquedas web; **Costos y límites**, en la consola, lo muestra día a día, y el bot se detiene al llegar al presupuesto mensual (10 dólares si no lo cambias).

Una herramienta sin su clave se comporta como si estuviera desactivada, y el bot solo dice que esa función no está disponible. Para los servicios con condiciones sobre compartir datos (bolsa, divisas), comprueba si se permite publicar sus datos en una sala compartida ([backlog › condiciones de los servicios externos](docs/BACKLOG.md#2-외부-서비스-약관), en coreano).

## Plataformas compatibles

| SO | Arquitecturas |
|---|---|
| macOS 13 o posterior | arm64, amd64 (icono de la barra de menús) |
| Linux | amd64, arm64, armv7 (Raspberry Pi de 32 bits), riscv64 |
| Windows 10 o posterior | amd64, arm64 (icono del área de notificación) |
| FreeBSD | amd64, arm64 (servicio y consola, sin icono) |

La Raspberry Pi tiene que ser una 2 o posterior, o una Zero 2 W (no una Pi 1, Zero ni Zero W).

Las claves y los tokens que escribes en la consola se guardan en el Llavero de macOS, en el **Administrador de credenciales** de Windows o, en Linux y FreeBSD, en un archivo solo para el propietario (`0600`) dentro de la carpeta de datos. Esos archivos se protegen solo con permisos, no están cifrados; en Windows, una carpeta de datos indicada con `--data-root` también se restringe a tu cuenta, SYSTEM y Administrators. Con `MASAMONG_SECRET_STORE=file` se usan archivos en todos los sistemas. Los archivos de configuración, los registros y las copias de seguridad nunca contienen una clave, solo una referencia a ella.

## Actualizar y desinstalar

**Actualizar:** en la consola, **Mantenimiento → Actualizar ahora**, o vuelve a ejecutar la línea de instalación. El bot en marcha se reinicia con la nueva versión.

**Parar por un tiempo:** `masamong stop` y `masamong autostart off`.

**Desinstalar** en macOS, Linux y FreeBSD:

```bash
curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh -s -- --uninstall
```

En Windows, en PowerShell:

```powershell
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/kim0040/masamong2/main/install.ps1))) -Uninstall -RemoveKeys
```

Esto detiene el bot y quita los programas. Tu carpeta de datos se conserva, con tus copias de seguridad dentro: macOS `~/Library/Application Support/Masamong`, Linux y FreeBSD `~/.local/share/masamong`, Windows `%APPDATA%\Masamong`. `-RemoveKeys` borra además las claves de API y el token del bot que Masamong guardó en Windows; omite `-RemoveKeys` para conservarlos. Para borrarlo todo, sigue [Remove Masamong completely](https://github.com/kim0040/masamong2/wiki/Installation#remove-masamong-completely) (en inglés).

## Documentación

La wiki está en inglés y coreano; los demás documentos están en coreano.

- [Wiki (inglés)](https://github.com/kim0040/masamong2/wiki/English) — instalación, inicio rápido, Discord, bloques de memoria, herramientas y límites, referencia de configuración, solución de problemas (fuente: [docs/wiki](docs/wiki/English.md))
- [Galería de capturas por idioma](docs/images/readme/README.md) · [Índice de documentación](docs/README.md) · [Backlog](docs/BACKLOG.md) · [Mapa del repositorio](docs/REPO_MAP.md)
- [Operaciones de memoria](docs/memory-operations.md) · [Herramientas e idiomas](docs/tools-and-languages.md) · [Política de datos brutos](docs/RAW_DATA_POLICY.md)

## Para desarrolladores

### Instalar con un agente de IA

¿Usas Claude Code, Codex, Cursor, Gemini CLI u otro agente de programación? Pega este prompt. El agente instala Masamong en ese equipo siguiendo [INSTALL.md](INSTALL.md); por defecto, con la descarga de la versión publicada, que no necesita Git ni Go. Muestra cada comando antes de ejecutarlo y pregunta antes de instalar lo que haga falta, como Git y Go para compilar desde el código fuente.

```text
Instálame Masamong. Primero lee entero https://raw.githubusercontent.com/kim0040/masamong2/main/INSTALL.md y luego sigue sus pasos uno a uno en este equipo. No me pidas pegar en este chat un token de Discord ni una clave de API; los escribiré yo en la consola de Masamong.
```

Lo mismo en una línea desde una terminal (bash o zsh). En PowerShell, `$(curl …)` no funciona: pon el texto del prompt de arriba entre comillas después de `claude` o `codex`.

```bash
claude "$(curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/INSTALL.md)"     # Codex: codex "$(curl -fsSL …)"
```

Con Gemini CLI, Cursor u otros agentes, pega el prompt en el chat del agente.

INSTALL.md son instrucciones en texto plano que puedes leer antes de dárselas. Las claves siempre van en la consola, nunca en el chat. La consola las guarda en el Llavero de macOS, en el Administrador de credenciales de Windows o, en Linux y FreeBSD, en un archivo que solo puede leer su propietario.

### Compilar desde el código fuente

Solo hace falta para cambiar el código. Requiere Git y Go 1.27 o posterior (macOS: `brew install git go`, y `xcode-select --install` para el icono de la barra de menús; Windows: `winget install Git.Git GoLang.Go` y después abre una PowerShell nueva; Linux: el Go de la distribución suele ser antiguo, así que descárgalo de https://go.dev/doc/install).

```bash
git clone https://github.com/kim0040/masamong2.git
cd masamong2
./install.sh      # macOS, Linux, FreeBSD; en macOS, --app crea además ~/Applications/Masamong.app
```

En Windows, ejecuta `powershell -ExecutionPolicy Bypass -File .\install.ps1` en lugar de `./install.sh`.

Para actualizar, ejecuta `git pull` y después otra vez el script de instalación; el servicio en marcha se reinicia con la nueva versión. Para desinstalar, `./install.sh --uninstall` (Windows: `install.ps1 -Uninstall`); los datos se conservan. Para una segunda instancia aparte: `masamong --data-root <carpeta> open`.

### Desarrollo

```bash
go test ./... && go vet ./...
python3 scripts/license_audit.py
make ui        # tras cambiar la consola, reconstruye ui/dist (también hay que incluirlo en el commit)
make try       # ejecuta una instancia de prueba separada de la real (~/.masamong-try)
               # Windows: powershell -ExecutionPolicy Bypass -File .\start-test.ps1 (opciones -Reset -Check -Stop)
```

Estructura del código y reglas: [CONTRIBUTING.md](CONTRIBUTING.md) y [wiki › Guía de desarrollo](https://github.com/kim0040/masamong2/wiki/Development-Guide). Nunca subas al repositorio ni publiques conversaciones reales, IDs de usuario, claves o bases de datos de producción. Informa de los problemas de seguridad al contacto indicado en [SECURITY.md](SECURITY.md).

## Colaboradores

- **Hyeonmin Kim (김현민)** — autor · [mini0227kim@gmail.com](mailto:mini0227kim@gmail.com)

Masamong es un proyecto de tiempo libre de un estudiante universitario, creado y cuidado entre clases y la vida cotidiana. Se usa a diario con amigos y se mejora siempre que hay tiempo, pero no ha pasado por el pulido de un producto de empresa: puede que te encuentres con detalles sin pulir, comodidades que faltan o respuestas lentas. Se comparte con la esperanza de que te resulte útil de todos modos.

Los informes de errores y las ideas son bienvenidos como incidencias; las respuestas pueden tardar, pero se leen todas las incidencias.

> Masamong 2 es el sucesor de [Masamong](https://github.com/kim0040/masamong) (Python, 2025–2026; repositorio archivado). Hereda sus funciones y lo aprendido al operarlo, reescrito en Go. El Masamong original dejó de recibir soporte y actualizaciones el 2026-10-13, y su configuración personal se puede importar ([cómo](docs/STORAGE.md#이전-봇-개인-설정-가져오기-migrationapply)).

## Licencia

El código y la documentación de Masamong se publican bajo la [Licencia MIT](LICENSE): cualquiera puede usarlos, cambiarlos y redistribuirlos gratis, conservando el aviso de copyright y de licencia.

- Cada biblioteca, fuente y conjunto de iconos de terceros que se distribuye con él tiene una licencia libre y redistribuible (MIT, BSD, Apache-2.0, ISC, MPL-2.0, SIL OFL 1.1); ninguna es de pago, no comercial, GPL ni AGPL. El controlador MySQL con licencia MPL-2.0 se usa sin modificar y se indica la ubicación de su código fuente. Véanse [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md), [THIRD_PARTY_LICENSES.txt](THIRD_PARTY_LICENSES.txt) y la [auditoría de licencias](docs/license-audit.md).
- El arte de la mascota y del banner se creó con generación de imágenes por IA (Grok, OpenAI) y luego se editó. Los créditos están en [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md#brand-artwork).
- La Licencia MIT cubre el **código**. Los datos de las API externas y el uso de esos servicios se rigen por las condiciones de cada empresa (véase [Costos y servicios externos](#costos-y-servicios-externos)).

## Aviso legal

- **Este es un proyecto personal.** Una sola persona crea y mantiene Masamong en su tiempo libre, no una empresa ni una organización. No hay ninguna promesa de soporte, actualizaciones o correcciones de seguridad.
- **Se ofrece tal cual.** Como dice la Licencia MIT, no hay garantía de ningún tipo, y el autor no es responsable de ningún daño derivado de su uso (pérdida de datos, facturas de API inesperadas, cuentas suspendidas, etc.).
- **Las respuestas de la IA pueden ser erróneas.** No uses las respuestas del bot, incluidas cotizaciones de acciones, tipos de cambio, noticias y predicciones de la suerte, para decisiones de inversión, salud, legales, de seguridad u otras decisiones importantes. Estas predicciones son solo por diversión.
- **Las publicaciones de desastres no sustituyen a las alertas oficiales.** Las publicaciones de terremotos y avisos meteorológicos pueden llegar tarde o faltar. Obtén la información de seguridad en los canales oficiales (alertas de emergencia, el servicio meteorológico nacional).
- **Tú pagas tus propios costos.** Todas las API externas se llaman con las claves de quien lo instala y se facturan a su cuenta. El límite de presupuesto ayuda, pero no puede garantizar que un proveedor no cobre más. Mantener las claves a salvo es tu responsabilidad.
- **Los registros de conversaciones y los datos personales son responsabilidad del operador.** Masamong almacena las conversaciones de las salas y las usa como memoria. Quien lo instale debe avisar a las personas de la sala y obtener su consentimiento, y debe cumplir las leyes aplicables (como las de protección de datos personales) y las condiciones de Discord, KakaoTalk y los demás servicios. Las funciones de retirada del consentimiento y borrado ayudan, pero no sustituyen a las obligaciones legales.
- **Cumple tú mismo las condiciones de cada servicio externo.** Algunas API gratuitas son solo para uso no comercial o prohíben compartir sus datos. Para un bot público o uso comercial, revisa las condiciones de cada servicio.
- **Marcas registradas**: Discord, KakaoTalk, Kakao Map y los nombres de los servicios de IA y de datos pertenecen a sus propietarios. Masamong no está afiliado ni patrocinado por ninguno de ellos, ni cuenta con su respaldo.
