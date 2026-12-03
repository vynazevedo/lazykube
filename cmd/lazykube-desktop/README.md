# lazykube-desktop

Janela nativa do lazykube, em modo demonstracao. Mostra a visao geral (N1), com dados de `internal/data.NewDemo()`, e a topologia viva de uma aplicacao (parte visual do N3), com dados sinteticos. Tudo vem pela fachada `internal/desktop`, que nunca le kubeconfig, nao fala com cluster e nao executa processo.

## Topologia viva (demonstracao)

- Dados: o adaptador de demo (`internal/desktop/topology_demo.go`) monta um `topology.Input` sintetico do Deployment `loja/checkout` em dois cenarios, estavel e rollout quebrado (rev 42 com pod em CrashLoopBackOff e prazo de progresso excedido), e chama `topology.Build`. Estado, colunas e posicoes sao do motor N3; o app nao recalcula nada.
- Fachada: `Facade.Topology()` devolve os dois cenarios ja calculados na abertura, como copia. O metodo nao recebe argumento da pagina; a troca de cenario e so no front.
- DTO limitado (`internal/desktop/topology.go`): ate 2 cenarios, 200 nos, 400 arestas, 8 lacunas e 7 colunas; texto sanitizado e com no maximo 96 caracteres; estado, cobertura, tipo e relacao saem de tabelas fixas (valor fora delas vira indeterminado, "Objeto" ou aresta descartada); linha e coluna limitadas. IDs sao opacos (`n1`, `n2`, ...), atribuidos na ordem do grafo: o ID do motor, que contem o UID, nunca sai da fachada, nem UID ou resourceVersion. Qualquer corte marca o cenario como parcial e truncado e conta o que ficou de fora. Golden do DTO em `internal/desktop/testdata/topology_demo.golden.json`.
- Tela: colunas Entrada, Servico, Workload, Revisoes e Pods (as vazias nao aparecem), cada no com tipo, nome e estado. O layout e o roteamento ficam em `frontend/layout.js`, sem DOM: as ligacoes sao ortogonais e passam so pelos corredores (sai pela lateral do cartao, desce no vao entre colunas, atravessa colunas no vao entre linhas e entra pela lateral do destino), desenhadas atras dos cartoes; nenhuma cruza um cartao. O grafo escala para a largura do painel, ate o minimo de 0,8 (abaixo disso o painel rola e a coluna do no selecionado e trazida a vista); abaixo de 1500 px de janela o detalhe vai para baixo do grafo. O traco mostra o estado da ligacao (a referencia ou rota resolvida; `controla` e sempre resolvida no motor), nao o do destino: a tabela de elos tem uma coluna para a ligacao e outra para o alvo, e a legenda diz isso. Clique, ou Tab e Enter, abre o detalhe com estado, cobertura, texto do motor e ligacoes.
- SVG proprio, sem biblioteca: elementos criados por DOM com `textContent` e classes, sem `innerHTML`, sem atributo `style` e sem codigo inline; a mesma CSP e a mesma guarda valem.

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

- Nenhuma porta: assets e chamadas passam pelo esquema interno `wails://localhost` dentro do processo. O e2e observa o binario de producao de forma continua, do exec ao fim da arvore inteira (app, WebKitWebProcess e WebKitNetworkProcess), sem amostragem: cada `socket`, `socketpair`, `bind`, `connect`, `listen`, `accept`, `accept4`, `io_uring_setup` e `sendto` com endereco para ate ser registrado. Falha com qualquer familia fora de `AF_UNIX` e `AF_NETLINK`, com qualquer `listen` ou `accept` (inclusive Unix) e com `io_uring`. Medido: so `AF_UNIX` para X11, D-Bus de sessao e de sistema e barramento de acessibilidade, e `AF_NETLINK` no WebKitNetworkProcess (monitor de rede do glib).
- Alcance da afirmacao: o selo da tela diz "não abre porta de rede", e e so isso que o observador prova: a arvore do app nao criou, ligou, escutou, aceitou nem conectou socket de rede, nem mandou `sendto` para endereco de rede, nas execucoes observadas, no ambiente do teste. Nao e afirmacao universal. Nao cobre descritor de socket recebido pronto de outro processo (por exemplo pelo D-Bus via SCM_RIGHTS) e usado com `recvmsg`, `read`, `write`, `send` ou `sendmsg` (ver Lacunas). O modo seccomp, exigido no CI, rodou de verdade no job Desktop Linux GTK3 (verde em a095305 e fc3bfb6, com o teste de SCM_RIGHTS dando o mesmo veredito do ptrace); cada SHA novo depende do proprio CI.
- Guarda antes de qualquer conteudo do app: a janela nasce oculta e o middleware responde 503 vazio a tudo, inclusive `runtime.js` e a ponte, ate a guarda nativa ser confirmada na thread principal. So entao a janela aparece e a pagina carrega. O Wails chama `load_uri` na criacao da janela, antes de qualquer gancho; essa primeira navegacao recebe o 503 e nao carrega asset nem ponte do app. Os scripts proprios do Wails ainda sao injetados nesse documento vazio, entao a afirmacao e ausencia de conteudo e ponte do app antes da guarda, nao ausencia de qualquer script. Se a guarda falhar ou nao instalar em 5 s, o app sai com codigo 1 sem ter mostrado a janela.
- CSP estrita enviada como cabecalho em toda resposta, inclusive erro, junto com `nosniff`, `no-referrer`, COOP, CORP, COEP e Permissions-Policy vazia.
- So os arquivos da lista em `guard.go` sao servidos; caminho nao canonico, query, metodo de escrita e qualquer `/wails/*` fora do runtime respondem erro.
- Ponte: o unico servico e a fachada. O middleware so deixa passar `Call` por nome para `Facade.Info`, `Facade.Overview` e `Facade.Topology`, sem argumento (um teste exige que a lista seja exatamente a dos metodos da fachada); Clipboard, Browser, Dialogs, Window, Events, Application e System recebem 403 antes de chegar ao Wails.
- Guarda nativa (`nav_linux.go`): `decide-policy` so permite navegar para `wails://localhost/`; nova janela, download e resposta sem tipo suportado sao ignorados; menu de contexto, ferramentas de desenvolvedor, clipboard por JS, WebGL, WebAudio e midia desligados.
- Frames, requisito: distingue dois atores. (a) Codigo proprio do frame filho nunca executa, nenhum frame carrega conteudo, e nada que rode no frame alcanca a ponte, o runtime ou o documento pai. (b) O codigo do documento principal pode usar a janela de um frame sobrevivente vazio, sem ganhar poder que ja nao tenha: por ela consegue o pai, o handler nativo e a chamada a `Facade.Overview` (200), as mesmas superficies que ja alcanca direto. (c) Sobreviventes conhecidos: frame com `src` e com `srcdoc` dentro de shadow root aberto e fechado, quatro casos. Motivo: nem o WebKitGTK 2.52 nem o Wails v3.1 tem opcao para impedir a criacao do elemento de frame (a CSP `frame-src 'none'` barra o carregamento, mas o elemento ainda cria um documento `about:blank` de mesma origem). A conclusao de (b) e condicional, nao prova de isolamento: vale com so assets fixos do app, CSP que bloqueia carregamento de frame e script inline, nenhum conteudo remoto ou dado real e fachada so com `Info`, `Overview` e `Topology` sinteticos (a superficie foi reavaliada com a entrada de `Topology`: metodo sem argumento, DTO limitado e sem UID, e o marcador dos frames tambem tenta chama-lo, com controle positivo no documento principal); XSS no documento principal ja alcanca a ponte e continua risco residual. Reavaliar antes de dados reais, novos assets, dependencias, janelas, bindings ou escrita. A aceitacao do limite (c) e decisao do usuario. A limitacao do Wails para bindings em frames (GHSA-2p5f-2gx8-mh8m) e separada, continua valendo e nao e corrigida pelo app.
- Decisao do usuario em 2026-12-03: aceitar os quatro sobreviventes vazios de (c) para a demonstracao N1, com o teste do marcador que falha se mudarem, sem extensao web nativa. Reavaliar antes de dados reais; XSS no documento principal continua risco residual. O N1 ainda depende da correcao da corrida do Wails, da revisao do Lynx e de CI verde no SHA final.
- Frames, como: a guarda instala, junto com o resto e antes da primeira navegacao, um script de usuario num mundo isolado (`frame_guard.js`, mundo `lazykube-guard`, invisivel para o JS da pagina) em todos os frames, no inicio do documento. Em frame filho ele remove o proprio elemento e para o carregamento: um frame sem `src` some ja na insercao, inclusive dentro de shadow root aberto ou fechado. No documento principal um `MutationObserver` do mesmo mundo remove `iframe`, `frame`, `object`, `embed`, `portal` e `fencedframe`; frame com `src` na arvore normal sai no proximo checkpoint de microtarefa, e uma chamada ao runtime iniciada pela janela dele nessa tarefa foi abortada nos casos testados.
- Frames, o que sobra: os quatro casos de (c) nao sao vistos pelo observador (que nao entra em shadow tree) nem contam em `window.length`, e o script em mundo isolado nao roda no documento inicial de frame com `src`; ficam como `about:blank` vazio ate a pagina os tirar. Fechar isso exigiria uma extensao web do WebKit (biblioteca `.so` no processo web, sinal `window-object-cleared`), que nao entra no N1.
- Frames, testes: o e2e cobre 16 formas de criar frame (createElement, `about:blank`, innerHTML, `srcdoc`, mesma origem, `frame`, `object`, `embed`, insertAdjacentHTML, adoptNode e shadow root aberto e fechado com e sem `src`/`srcdoc`) e exige zero frames contados e nenhum conteudo carregado. Para (a): os filhos `srcdoc` e `src` carregariam um marcador de execucao controlada (`e2e_marker.js`, so na build de teste) que tenta ponte, runtime, pai e handler nativo e grava cada resultado por dois canais que o teste le; o mesmo marcador roda no documento principal como controle positivo, e sem esse controle o teste falha. Nenhum filho pode registrar execucao, e caso sem observacao conta como falha. Mutacao conferida: liberando `frame-src`, a guarda de navegacao e o script de frames, os filhos executam e o teste falha. Para os 12 casos fora de (c) exige tambem elemento removido e nenhum acesso ao pai, ao handler ou ao runtime depois da microtarefa; os quatro de (c) sao fixados como sobreviventes e o teste falha se mudarem.
- Perfil do WebKit privado: antes de iniciar o GTK, `XDG_DATA_HOME` e `XDG_CACHE_HOME` do processo apontam para `$XDG_RUNTIME_DIR/lazykube-desktop-<pid>-*` (0700; cai para o diretorio temporario se o runtime dir nao for privado). O app vira subreaper (`PR_SET_CHILD_SUBREAPER`), entao descendentes orfaos voltam para ele. Ao sair espera ate 2 s por todos os descendentes, manda SIGTERM, espera 1 s, manda SIGKILL e espera mais 1 s (no maximo 4 s); so entao apaga a arvore e confere que ela sumiu. Se algum processo nao morrer ou a remocao falhar, o app nao segue em silencio: imprime o caminho e o erro, sai com codigo 1 e a proxima abertura tenta de novo. Perfis de processos mortos (SIGKILL, crash, falha anterior) sao apagados na abertura seguinte, sem seguir symlink, so se forem privados do usuario, e uma falha nessa varredura tambem e relatada. `sessionStorage` fica em memoria do WebKit. O e2e confere que nada fica no HOME nem no runtime dir depois da saida.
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
| `wails:runtime:ready` | so a primeira da vida da janela chega ao Wails (filtro abaixo); ela emite `WindowRuntimeReady` e reexecuta JS pendente do proprio Wails |
| `wails:event:emit:<nome>` | recusada: `AllowSimpleEventEmit` desligado |
| outro `wails:*` | erro de log |
| sem prefixo `wails:` | `RawMessageHandler`, nulo neste app: descartada |
| qualquer `wails:*` vindo de frame filho | descartada pelo Go; frames filhos sao removidos, exceto os de shadow root descritos em Frames, o que sobra |

Filtro antes do Wails (`nav_linux.go`, `message_gate.go`): o Wails v3.1.0 trata cada mensagem numa goroutine propria, e em `wails:runtime:ready` le `options.DisableResize` e chama `SetResizable`, que escreve o mesmo campo sem lock (`webview_window.go:888` e `:591`). Duas mensagens concorrentes sao data race real (achado do Lynx com o binario filho instrumentado, saida 66). O app nunca chama `SetResizable` nem muda opcoes da janela depois de criada; quem gerava as mensagens concorrentes era a propria pagina, e qualquer pagina pode repeti-las. A guarda instala, antes de servir qualquer documento do app, um filtro no sinal `script-message-received::external` do content manager: bloqueia o handler do Wails (exige exatamente um; senao o app nao abre), recebe cada mensagem, deixa passar so a primeira `wails:runtime:ready` da vida da janela e reemite as permitidas para o handler do Wails. Como so uma chega ao Wails em toda a vida da janela, nunca ha dois `HandleMessage` de `runtime:ready` em voo, por construcao; nao depende de saber quando o anterior terminou (`WindowRuntimeReady` sai antes do trecho vulneravel e nao serviria como fim). Uma versao anterior rearmava o filtro a cada documento carregado e ainda admitia duas execucoes de documentos diferentes (achado do Lynx). Antes da guarda nenhuma mensagem chega: ate la todo pedido ao app recebe 503, nenhum documento carrega o `runtime.js`, e os scripts de usuario do proprio Wails nao mandam `runtime:ready`. Recarga: a navegacao para o proprio `index.html` continua permitida; o documento novo funciona (a fachada e chamada por HTTP), mas o `runtime:ready` dele e descartado, `WindowRuntimeReady` nao dispara de novo e o Wails segue com o estado do primeiro documento (`runtimeLoaded` verdadeiro, JS executado direto). Nada no app depende de um segundo `WindowRuntimeReady`. O WebKitGTK nao informa de qual frame veio a mensagem, entao o filtro nao separa frame de documento principal; o codigo proprio de frame filho nao executa (marcador acima). Regressao sem janela (`message_gate_test.go`): o `HandleMessage` real do Wails, em subprocesso com race, recebe so o que o filtro admite de quatro documentos com dois `runtime:ready` cada, todos soltos ao mesmo tempo; com o rearme por documento o teste falha com o data race `:888`/`:591`, e o controle serial passa.

Correcao upstream proposta, nao aplicada (sem fork ou `replace` sem decisao do CEO): em `HandleMessage`, `wails:runtime:ready` deveria ler a opcao sob o mesmo mutex de `pendingJS` e chamar `SetResizable` so na primeira vez (`if !w.runtimeLoaded`), ou `SetResizable` deveria proteger `options.DisableResize` com mutex.

O e2e manda cada uma, variantes malformadas, 20000 mensagens em rajada e um payload de 1 MiB, e confere que a janela continua respondendo so com a fachada, sem socket e com a pagina intacta, e que depois da guarda o Wails viu exatamente um `runtime:ready`. O CI roda o e2e duas vezes, a segunda com `-race` tambem nos binarios filhos (`GOFLAGS=-race`); sem o filtro essa segunda falha com o data race. A rajada nao prova ausencia de negacao de servico sem limite.

## Testes

```
CGO_ENABLED=1 go test -tags production,gtk3 .
CGO_ENABLED=1 go test -tags production,gtk3,e2e -v .
```

O primeiro cobre guarda de URL, allowlist da ponte, middleware fechado antes da guarda, inventario de assets, ausencia de codigo inline, checksums das fontes, versao exata do Wails, permissoes, perfil privado, limpeza com filho que ignora SIGTERM, neto orfao, falha de remocao relatada, varredura que relata e repete na abertura seguinte e perfil de execucao morta por SIGKILL, o modo `100755` do `build.sh` no git e o artefato do `build.sh` sem codigo de teste.

O segundo precisa de X11 (no CI, `xvfb-run` com `dbus-run-session`) e nunca vira skip: sem display, `xwininfo` ou `python3` ele falha. Casos:

- binario de producao do `build.sh`, sem sonda, observado do exec ao fim: abre, mostra a janela, recebe SIGTERM e sai 0 sem socket de rede, sem listener e sem deixar perfil;
- binario com a sonda `e2e_probe.js`: render, fontes (cada uma das sete `FontFace` carregada, arquivo servido e familia em uso no titulo, texto e mono), bloqueios de CSP e navegacao, ponte, mensagens nativas, 16 ataques de frame (inclusive shadow root) e ordem guarda antes de qualquer 200;
- topologia na mesma sonda: abre a tela pela navegacao, confere as cinco colunas, 9 nos e 10 ligacoes no cenario estavel, 3 nos quebrados, 1 ligacao em atencao e 13 elos na tabela no rollout quebrado, o detalhe do pod `checkout-9c2d-x` ao clicar nele, com as 2 ligacoes dele destacadas, e a volta para a visao geral; Tambem confere que o grafo cabe no painel com escala de pelo menos 0,8, que nenhum ponto de ligacao (amostrado a cada 3 px nos dois cenarios) cai dentro de um cartao, que o no selecionado fica a vista e que Deployment para o ReplicaSet 42 aparece como ligacao resolvida e alvo quebrado;
- guarda atrasada 2 s: a navegacao inicial recebe 503, nenhum 200 antes da guarda e a janela so aparece depois;
- guarda com falha injetada: sai 1, nada servido alem de 503 e janela nunca visivel;
- binario de teste sem opt-in recusa abrir;
- controles do observador: pega socket inet, inet6, bind, listen inet e listen Unix num neto (`sh` chamando `python3`), e falha se a instrumentacao nao instalar;
- descritores recebidos por SCM_RIGHTS: um processo de fora entrega ao alvo observado um TCP ja conectado, um listener pronto e um UDP; o alvo usa os tres e o teste confere que os dados chegaram e que o veredito do observador e exatamente `accept4` no listener e `sendto` com endereco inet;
- programa BPF do seccomp interpretado contra cada syscall observada, `sendto` com e sem endereco, x32 e outra arquitetura.

O observador usa seccomp com `SECCOMP_FILTER_FLAG_NEW_LISTENER`: o filtro e instalado antes do exec, herdado por toda a arvore, e cada chamada observada fica bloqueada ate o supervisor registrar. O fim da observacao e o POLLHUP do listener, que so acontece quando o ultimo processo filtrado sai. Quando o proprio ambiente ja tem um supervisor seccomp (EBUSY, caso do sandbox de agente usado no desenvolvimento), a suite cai para ptrace de toda a arvore (threads, forks e execs) com parada em toda syscall; o CI exige o modo seccomp com `LAZYKUBE_NETWATCH_REQUIRE=seccomp`.

## CI

O job `desktop` em `.github/workflows/ci.yaml` roda em ubuntu-24.04 com WebKit2GTK 4.1: verificacao e tidy do modulo, vet das duas builds, recusa das tags proibidas, artefato pelo `build.sh` com conferencia das tags, testes com `-race`, e2e completo sob Xvfb, golangci-lint das duas builds e govulncheck. O job entra no gate final.

## Lacunas conhecidas

- Nao ha contexto WebKit efemero no Wails v3.1 com GTK3: o perfil e persistente no formato, mas privado, por execucao e apagado ao sair. Para dados reais e preciso um requisito de isolamento e limpeza revisado por plataforma.
- O redirecionamento de `XDG_DATA_HOME` vale para o processo inteiro: fontes e icones do usuario em `~/.local/share` nao sao vistos pelo app (as fontes da interface sao embutidas).
- O canal nativo `postMessage` continua alcancavel pela pagina principal (arrastar, redimensionar, maximizar, um runtime pronto por janela). O filtro so corta `runtime:ready` alem da primeira da janela; outras corridas internas do Wails ficam cobertas apenas pelo que o e2e com race exercita.
- O Wails injeta scripts proprios em todo documento (shim de blob e guarda de frame filho) e executa o `runtime.Core` no load; isso tambem roda no documento vazio do 503.
- `build.sh` e o caminho validado do artefato; ele nao impede outro comando de build. A garantia do que se distribui e do pipeline que usa o `build.sh` e confere o resultado.
- O runtime JS do Wails usa `sessionStorage` e expoe no modulo as APIs de Clipboard, Browser e Dialogs; as chamadas sao barradas no middleware, nao no JS.
- Descritor recebido por SCM_RIGHTS: o observador nao ve o `recvmsg` que entrega o descritor, nem `read`, `write`, `send` sem endereco ou `sendmsg` num socket recebido. Ele ve `accept` num listener recebido e `connect` ou `sendto` com endereco de rede num socket recebido. Os peers `AF_UNIX` do app sao X11, D-Bus de sessao e de sistema e acessibilidade, e o D-Bus pode passar descritores; o teste adversarial fixa exatamente o que e e o que nao e detectado.
- Perfil: depois de SIGKILL ou crash, ou se a limpeza falhar, fica no disco o diretorio `lazykube-desktop-<pid>-*` com `data` e `cache` do WebKit (armazenamento local e cache de recursos da pagina, nesta etapa so dados sinteticos da demo); `sessionStorage` vive na memoria do WebKit e some com o processo. Ele e apagado na proxima abertura do app, ou antes pelo sistema se estiver em `$XDG_RUNTIME_DIR` (tmpfs, limpo no fim da sessao do usuario). No fallback para o diretorio temporario nao ha garantia de tmpfs nem de remocao fisica. Processo em espera nao interrompivel que nem SIGKILL termina so e relatado, sem teste. Um pid reaproveitado por outro processo vivo adia a varredura daquele perfil.
- Windows e macOS nao validados.
