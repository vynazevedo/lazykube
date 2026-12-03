# lazykube-desktop

Janela nativa do lazykube. Nesta etapa (N1) mostra so a visao geral em modo demonstracao: os dados vem de `internal/data.NewDemo()` pela fachada `internal/desktop`, que nunca le kubeconfig, nao fala com cluster e nao executa processo.

## Por que um modulo separado

O binario de terminal `cmd/lazykube` continua sem CGo e sem nenhuma dependencia nova. Este diretorio e um modulo Go proprio (`go.mod` aqui, com `replace` para a raiz), entao:

- `go.mod` e `go.sum` da raiz nao mudam e `go build ./...` na raiz nao enxerga o Wails;
- o build de `cmd/lazykube` com `CGO_ENABLED=0 -trimpath -buildvcs=false` sai byte a byte igual ao de antes desta etapa;
- o desktop precisa de CGo, WebKit e GTK, e isso fica restrito a quem compila este modulo.

## Build

Linux, unica plataforma validada nesta etapa:

```
cd cmd/lazykube-desktop
CGO_ENABLED=1 go build -tags production,gtk3 -trimpath -ldflags "-s -w" -o lazykube-desktop .
```

- `production` e obrigatoria: sem ela o build falha de proposito (`tags_dev.go`). Ela tira o proxy de servidor de desenvolvimento e o HTML padrao do Wails.
- `gtk3` e obrigatoria no Linux enquanto a maquina alvo tiver so WebKit2GTK 4.1. No Wails v3.1 o padrao e GTK4 com WebKitGTK 6.0, e o caminho GTK3 e legado.
- `server`, `mcp`, `dev` e `devtools` sao recusadas no build (`tags_forbidden.go`). `server` e `mcp` sao os unicos caminhos do pacote `application` que abrem porta de rede.

Wails fixado em `v3.1.0`, a versao estavel mais recente em 2026-12-02 (v3.0.1 nao existe; v3.2.0 so tem nightly). Baixado pelo proxy oficial com conferencia no sum.golang.org.

## Dependencias por plataforma

| Plataforma | Runtime | Build | Estado |
| --- | --- | --- | --- |
| Linux | libwebkit2gtk-4.1, libgtk-3, libsoup-3.0, libjavascriptcoregtk-4.1, glib 2 | os mesmos pacotes `-dev`, pkg-config, gcc | validado em Ubuntu 24.04 com WebKitGTK 2.52.6 sob WSLg |
| Windows | WebView2 Runtime (Edge) | Go; sem CGo | compila (`go vet` ok) e recusa abrir: falta validar guarda de navegacao, CSP e sockets |
| macOS | WKWebView do sistema | Xcode Command Line Tools; CGo | nao compilado nesta maquina; recusa abrir pelo mesmo motivo |

Fora do Linux com GTK3 o binario sai na hora com erro (`nav_other.go`): a guarda de navegacao nativa so existe para WebKitGTK, e o modelo de ameaca exige a matriz dos tres sistemas antes de abrir em outro.

## Medidas (Linux, WSLg, 2026-12-02)

| Medida | Valor |
| --- | --- |
| Binario com `-s -w` | 10.7 MB (10747408 bytes) |
| Assets embutidos | 627 KiB, quase tudo fonte |
| Janela mapeada apos o exec | 449 ms a frio, 220 a 247 ms a quente |
| Memoria do processo do app | RSS 181 MB, PSS 111 MB |
| WebKitWebProcess | RSS 341 a 350 MB, PSS 274 a 283 MB |
| WebKitNetworkProcess | RSS 48 MB, PSS 20 MB |

No WSLg nao ha DRI3 e o WebKit renderiza por software, o que pesa no WebKitWebProcess. Falta medir em Linux nativo.

## Modelo de seguranca desta etapa

- Nenhuma porta: assets e chamadas passam pelo esquema interno `wails://localhost` dentro do processo. O teste e2e amostra os sockets de toda a arvore de processos (app, WebKitWebProcess e WebKitNetworkProcess) durante o uso e falha com qualquer socket TCP, UDP ou raw, ou Unix em escuta.
- CSP estrita enviada como cabecalho em toda resposta, inclusive erro, junto com `nosniff`, `no-referrer`, COOP, CORP, COEP e Permissions-Policy vazia.
- So os arquivos da lista em `guard.go` sao servidos; caminho nao canonico, query, metodo de escrita e qualquer `/wails/*` fora do runtime respondem erro.
- Ponte: o unico servico e a fachada. O middleware so deixa passar `Call` por nome para `Facade.Info` e `Facade.Overview`, sem argumento; Clipboard, Browser, Dialogs, Window, Events, Application e System recebem 403 antes de chegar ao Wails.
- Guarda nativa (`nav_linux.go`): `decide-policy` so permite navegar para `wails://localhost/`; nova janela, download e resposta sem tipo suportado sao ignorados; menu de contexto, ferramentas de desenvolvedor, clipboard por JS, WebGL, WebAudio e midia desligados. Iframe `srcdoc` tambem cai na guarda.
- Permissoes de microfone, camera, localizacao, notificacao e leitura de clipboard negadas.
- Interface so com `textContent`; nenhum script ou estilo inline, nenhum `eval`, nenhuma URL externa. Fontes embutidas com origem e sha256 em `frontend/fonts/FONTES.md`.

## Testes

```
CGO_ENABLED=1 go test -tags production,gtk3 .
CGO_ENABLED=1 go test -tags production,gtk3,e2e -run TestDesktopE2E -v .
```

O primeiro cobre guarda de URL, allowlist da ponte, middleware, inventario de assets, ausencia de codigo inline, checksums das fontes, versao exata do Wails e permissoes. O segundo precisa de sessao grafica: compila um binario com a sonda `e2e_probe.js`, abre a janela com `KUBECONFIG=/dev/null` e `HOME` temporario, confere o render da visao geral, as fontes, o bloqueio de eval, inline, fetch, imagem, iframe, window.open e navegacao externa, as respostas da ponte e a ausencia de sockets. A sonda devolve o resultado por uma navegacao que a propria guarda bloqueia, sem abrir canal novo.

## Lacunas conhecidas

- O WebKit usa o perfil padrao persistente: cria `~/.cache/lazykube-desktop` e `~/.local/share/lazykube-desktop` (so arquivos `salt` e um banco HSTS vazio na medicao). O Wails v3.1 com GTK3 nao expoe contexto efemero.
- A pagina ainda alcanca o canal nativo `postMessage` do Wails, que so aceita arrastar e redimensionar a janela e o aviso de runtime pronto; emissao de evento simples fica desligada.
- O runtime JS do Wails usa `sessionStorage` e expoe no modulo as APIs de Clipboard, Browser e Dialogs; as chamadas sao barradas no middleware, nao no JS.
- Windows e macOS nao validados.
