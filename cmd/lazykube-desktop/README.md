# lazykube-desktop

Janela nativa do lazykube. Nesta etapa (N1) mostra so a visao geral em modo demonstracao: os dados vem de `internal/data.NewDemo()` pela fachada `internal/desktop`, que nunca le kubeconfig, nao fala com cluster e nao executa processo.

## Por que um modulo separado

O binario de terminal `cmd/lazykube` continua sem CGo e sem nenhuma dependencia nova. Este diretorio e um modulo Go proprio (`go.mod` aqui, com `replace` para a raiz), entao:

- `go.mod` e `go.sum` da raiz nao mudam e `go build ./...` na raiz nao enxerga o Wails;
- o build de `cmd/lazykube` com `CGO_ENABLED=0 -trimpath -buildvcs=false` sai byte a byte igual ao de antes desta etapa;
- o desktop precisa de CGo, WebKit e GTK, e isso fica restrito a quem compila este modulo.

## Build

Linux, unica plataforma validada nesta etapa. O artefato distribuivel sai so por `build.sh`, que fixa as tags, valida `VERSION` e carimba a versao:

```
cd cmd/lazykube-desktop
VERSION=v0.10.0 ./build.sh lazykube-desktop
```

- `production` e obrigatoria: sem ela o build falha de proposito (`tags_dev.go`). Ela tira o proxy de servidor de desenvolvimento e o HTML padrao do Wails.
- `gtk3` e obrigatoria no Linux enquanto a maquina alvo tiver so WebKit2GTK 4.1. No Wails v3.1 o padrao e GTK4 com WebKitGTK 6.0, e o caminho GTK3 e legado.
- `server`, `mcp`, `dev` e `devtools` sao recusadas no build (`tags_forbidden.go`). `server` e `mcp` sao os unicos caminhos do pacote `application` que abrem porta de rede.
- `e2e` so existe para a suite de testes e nunca entra no artefato: `build.sh` nao a usa, `TestReleaseBuildCarriesNoTestCode` compila pelo `build.sh` e falha se o build info tiver outra tag ou se o binario tiver qualquer marcador da sonda, e o CI repete a checagem. Mesmo compilado por engano, o binario de teste recusa abrir sem `LAZYKUBE_DESKTOP_E2E=1`.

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

- Nenhuma porta: assets e chamadas passam pelo esquema interno `wails://localhost` dentro do processo. O e2e observa o binario de producao de forma continua, do exec ao fim da arvore inteira (app, WebKitWebProcess e WebKitNetworkProcess), sem amostragem: cada `socket`, `socketpair`, `bind`, `connect`, `listen`, `accept`, `accept4` e `io_uring_setup` para ate ser registrado. Falha com qualquer familia fora de `AF_UNIX` e `AF_NETLINK`, com qualquer `listen` ou `accept` (inclusive Unix) e com `io_uring`. Medido: so `AF_UNIX` para X11, D-Bus de sessao e de sistema e barramento de acessibilidade, e `AF_NETLINK` no WebKitNetworkProcess (monitor de rede do glib).
- Guarda antes de qualquer conteudo: a janela nasce oculta e o middleware responde 503 vazio a tudo, inclusive `runtime.js` e a ponte, ate a guarda nativa ser confirmada na thread principal. So entao a janela aparece e a pagina carrega. O Wails chama `load_uri` na criacao da janela, antes de qualquer gancho; essa primeira navegacao recebe o 503 e nao executa script da pagina. Se a guarda falhar ou nao instalar em 5 s, o app sai com codigo 1 sem ter mostrado a janela.
- CSP estrita enviada como cabecalho em toda resposta, inclusive erro, junto com `nosniff`, `no-referrer`, COOP, CORP, COEP e Permissions-Policy vazia.
- So os arquivos da lista em `guard.go` sao servidos; caminho nao canonico, query, metodo de escrita e qualquer `/wails/*` fora do runtime respondem erro.
- Ponte: o unico servico e a fachada. O middleware so deixa passar `Call` por nome para `Facade.Info` e `Facade.Overview`, sem argumento; Clipboard, Browser, Dialogs, Window, Events, Application e System recebem 403 antes de chegar ao Wails.
- Guarda nativa (`nav_linux.go`): `decide-policy` so permite navegar para `wails://localhost/`; nova janela, download e resposta sem tipo suportado sao ignorados; menu de contexto, ferramentas de desenvolvedor, clipboard por JS, WebGL, WebAudio e midia desligados. Iframe `srcdoc` tambem cai na guarda. Iframe sem `src` ainda cria um documento `about:blank` de mesma origem, que nao passa por `decide-policy`; ver mensagens nativas abaixo.
- Perfil do WebKit privado: antes de iniciar o GTK, `XDG_DATA_HOME` e `XDG_CACHE_HOME` do processo apontam para `$XDG_RUNTIME_DIR/lazykube-desktop-<pid>-*` (0700; cai para o diretorio temporario se o runtime dir nao for privado), apagado ao sair depois que os processos do WebKit terminam (espera ate 2 s, depois SIGTERM nos proprios filhos e mais 1 s), para nenhum deles recriar arquivos depois da remocao. Perfis de processos mortos (SIGKILL, crash) sao apagados na proxima abertura, sem seguir symlink e so se forem privados do usuario. `sessionStorage` fica em memoria do WebKit. O e2e confere que nada fica no HOME nem no runtime dir depois da saida.
- Permissoes de microfone, camera, localizacao, notificacao e leitura de clipboard negadas.
- Interface so com `textContent`; nenhum script ou estilo inline, nenhum `eval`, nenhuma URL externa. Fontes embutidas com origem e sha256 em `frontend/fonts/FONTES.md`.

## Mensagens nativas do Wails v3.1.0

O canal `window.webkit.messageHandlers.external` nao passa pelo middleware. Inventario do que o Go trata (`App.handleWindowMessage` e `WebviewWindow.HandleMessage`):

| Mensagem | Efeito |
| --- | --- |
| `wails:drag` | inicia arrasto da janela com o ultimo clique |
| `wails:drag:doubleclick` | alterna maximizar |
| `wails:resize:<borda>` | inicia redimensionamento; borda desconhecida vira erro de log |
| `wails:non-client-region:<json>` | sem efeito no Linux (no-op) |
| `wails:runtime:ready` | emite `WindowRuntimeReady` e reexecuta JS pendente do proprio Wails |
| `wails:event:emit:<nome>` | recusada: `AllowSimpleEventEmit` desligado |
| outro `wails:*` | erro de log |
| sem prefixo `wails:` | `RawMessageHandler`, nulo neste app: descartada |
| qualquer `wails:*` vindo de frame filho | descartada pelo Go |

O e2e manda cada uma, variantes malformadas, 20000 mensagens em rajada e um payload de 1 MiB, e confere que a janela continua respondendo so com a fachada, sem socket e com a pagina intacta. Num iframe `about:blank` de mesma origem o handler existe; o teste prova por contagem de `WindowRuntimeReady` entre marcadores que `wails:runtime:ready` do frame principal chega e o do frame filho nao.

## Testes

```
CGO_ENABLED=1 go test -tags production,gtk3 .
CGO_ENABLED=1 go test -tags production,gtk3,e2e -v .
```

O primeiro cobre guarda de URL, allowlist da ponte, middleware fechado antes da guarda, inventario de assets, ausencia de codigo inline, checksums das fontes, versao exata do Wails, permissoes, perfil privado e varredura de perfis antigos, e o artefato do `build.sh` sem codigo de teste.

O segundo precisa de X11 (no CI, `xvfb-run` com `dbus-run-session`) e nunca vira skip: sem display, `xwininfo` ou `python3` ele falha. Casos:

- binario de producao do `build.sh`, sem sonda, observado do exec ao fim: abre, mostra a janela, recebe SIGTERM e sai 0 sem socket de rede, sem listener e sem deixar perfil;
- binario com a sonda `e2e_probe.js`: render, fontes, bloqueios de CSP e navegacao, ponte, mensagens nativas, frame filho, e ordem guarda antes de qualquer 200;
- guarda atrasada 2 s: a navegacao inicial recebe 503, nenhum 200 antes da guarda e a janela so aparece depois;
- guarda com falha injetada: sai 1, nada servido alem de 503 e janela nunca visivel;
- binario de teste sem opt-in recusa abrir;
- controles do observador: pega socket inet, inet6, bind, listen inet e listen Unix num neto (`sh` chamando `python3`), e falha se a instrumentacao nao instalar.

O observador usa seccomp com `SECCOMP_FILTER_FLAG_NEW_LISTENER`: o filtro e instalado antes do exec, herdado por toda a arvore, e cada chamada observada fica bloqueada ate o supervisor registrar. O fim da observacao e o POLLHUP do listener, que so acontece quando o ultimo processo filtrado sai. Quando o proprio ambiente ja tem um supervisor seccomp (EBUSY, caso do sandbox de agente usado no desenvolvimento), a suite cai para ptrace de toda a arvore (threads, forks e execs) com parada em toda syscall; o CI exige o modo seccomp com `LAZYKUBE_NETWATCH_REQUIRE=seccomp`.

## CI

O job `desktop` em `.github/workflows/ci.yaml` roda em ubuntu-24.04 com WebKit2GTK 4.1: verificacao e tidy do modulo, vet das duas builds, recusa das tags proibidas, artefato pelo `build.sh` com conferencia das tags, testes com `-race`, e2e completo sob Xvfb, golangci-lint das duas builds e govulncheck. O job entra no gate final.

## Lacunas conhecidas

- Nao ha contexto WebKit efemero no Wails v3.1 com GTK3: o perfil e persistente no formato, mas privado, por execucao e apagado ao sair. Depois de SIGKILL ou crash ele fica em `$XDG_RUNTIME_DIR` (tmpfs, 0700) ate a proxima abertura ou o fim da sessao do usuario.
- O redirecionamento de `XDG_DATA_HOME` vale para o processo inteiro: fontes e icones do usuario em `~/.local/share` nao sao vistos pelo app (as fontes da interface sao embutidas).
- O canal nativo `postMessage` continua alcancavel pela pagina principal (arrastar, redimensionar, maximizar, runtime pronto). Bloquear exigiria alterar o Wails; o efeito e so de janela.
- O Wails injeta scripts proprios em todo documento (shim de blob e guarda de frame filho) e executa o `runtime.Core` no load; isso tambem roda no documento vazio do 503.
- O runtime JS do Wails usa `sessionStorage` e expoe no modulo as APIs de Clipboard, Browser e Dialogs; as chamadas sao barradas no middleware, nao no JS.
- O observador cobre syscalls de criacao e uso de socket na arvore; um descritor de socket inet recebido pronto por SCM_RIGHTS de um processo externo nao passaria por `socket()`. Nenhum peer do app oferece isso hoje (so X11, D-Bus e acessibilidade).
- Windows e macOS nao validados.
