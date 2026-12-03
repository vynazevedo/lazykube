# Guardrails de acoes

O processo inicia somente leitura. Apenas `--read-write` habilita a tentativa de
acoes nesta execucao. Nao existe persistencia nem tecla para alterar a politica.
`Environment.ReadOnly`, `Environment.Protected` e configuracao invalida prevalecem
sobre a flag. Somente nomes exatos configurados em `--protected-contexts` sao
protegidos; nao ha classificacao por substring. O resolvedor de ambientes e o ponto
de extensao para selecao de contexto.

`Session` fixa contexto, namespace, identidade local da sessao e geracao.
`Executor` recebe clientes vinculados a essa sessao. Ao trocar contexto ou
identidade, o consumidor fecha a fonte anterior, cria outra e descarta previews.
`Close` cancela operacoes ativas; nao ha redirecionamento para outro cliente.
A identidade registrada e local, nao uma afirmacao sobre o usuario autenticado
pelo servidor. Nenhuma credencial participa dela.

`Prepare` valida politica, SSAR exata e UID/resourceVersion, registra a tentativa
e executa dry-run server-side. O preview tem prazo de dois minutos e um ID de uso
unico. `Execute` exige confirmacao, repete SSAR e valida a identidade do recurso,
sincroniza a intencao no audit e faz uma unica requisicao, sem repeticao do
cliente. Leituras, SSAR e escritas do executor fazem uma tentativa cada; a falha
vira recusa e so um gesto novo repete. O cliente de acoes e a SSAR usam
transporte proprio, so HTTP/1.1 e uma conexao por requisicao, para que o net/http
tambem nao reenvie em conexao ociosa fechada ou GOAWAY. TLS, CA e certificados em
arquivo sao relidos a cada conexao; exec plugin, impersonation, proxy e
tls-server-name do kubeconfig sao preservados. Informers e listas mantem os proprios
retries. Todo redirect HTTP e recusado no cliente de acoes e
na SSAR: um 3xx em dry-run reprova o preview, sem segundo request. Delete, edit,
cordon, uncordon e scale para zero exigem o nome do recurso. Nao existe create. Edit usa PUT de um objeto
existente com UID e resourceVersion. `SupportsAction` e a allowlist compartilhada
pelo executor e pelos futuros handlers: todos os GVRs abaixo usam versao v1.

| Grupo | Recurso | Acoes elegiveis |
| --- | --- | --- |
| core | pods | delete, edit, exec e port-forward reservados |
| core | configmaps, services | edit |
| apps | deployments, statefulsets | delete, edit, scale, restart |
| apps | daemonsets | delete, edit, restart |
| batch | jobs, cronjobs | delete, edit |
| core | nodes | cordon, uncordon |

Grupos, versoes e recursos fora dessa lista sao negados antes de SSAR ou dry-run.
Nao ha acao generica para Secrets, RBAC, admission, PV ou CRs. Prepare audita
negativas com ID e desfecho seguro, sem intent mutante. O preflight de Execute
recebe um contexto limitado ao prazo restante e verifica novamente a expiracao
depois da autorizacao, da validacao e do intent duravel, imediatamente antes do
envio. Vencimento antes do envio e cancelamento, nunca sucesso ou tentativa nova.

| Acao | SSAR de leitura | SSAR de escrita | Dry-run |
| --- | --- | --- | --- |
| Delete | get no recurso | delete no recurso | All |
| Scale | get em recurso/scale | update em recurso/scale | All |
| Restart | get no recurso | patch no recurso | All |
| Edit existente | get no recurso | update no recurso | All |
| Cordon e uncordon | get nodes | patch nodes | All |
| Exec reservado | get pods | create pods/exec para POST | sem suporte ativo |
| Port-forward reservado | get pods | create pods/portforward para POST | sem suporte ativo |

Todas incluem grupo, versao, namespace e nome exatos. O transporte ativo ainda
nao esta habilitado. Sua implementacao deve escolher e testar um unico protocolo;
WebSocket com GET exige alterar a SSAR para get no subrecurso. Nao ha fallback.
Port-forward aceita somente loopback e deve terminar com a sessao. Shell local,
create, Helm write e nodes/proxy nao fazem parte deste executor. A coleta de rede
via proxy fica desativada nas fontes reais.

O audit JSONL contem somente campos definidos em `AuditEvent`. Nao recebe payload,
comando, resposta do servidor ou credencial. O diretorio e 0700 e cada arquivo e
0600, com verificacao de proprietario, links e tipo. Sao dez arquivos no total,
com limite de 10 MiB por arquivo e descarte apos 30 dias. A limpeza ocorre antes
de gravar cada evento; um processo inativo nao faz limpeza em segundo plano.
Um segmento so e removido quando todos os seus registros e a data de modificacao
ultrapassam 30 dias. A verificacao de arquivos antigos usa leitura limitada por
linha e por segmento. Se dez segmentos estiverem ocupados e a rotacao exigir
sobrescrever registros ainda retidos, o audit falha e bloqueia novas acoes.
Nao se apagam registros recentes para liberar espaco. Qualquer falha bloqueia
novas acoes neste executor. Falha apos
o envio preserva resultado desconhecido quando nao ha confirmacao do servidor;
nao ha repeticao automatica.

Escritor e leitor do audit usam a mesma abertura. Em Linux o caminho e percorrido
por descritores desde a raiz, um componente por vez, sem deixar o kernel seguir links:

- cada diretorio precisa ser de root ou do proprio usuario, sem escrita de grupo ou
  outros. Escrita so e tolerada com sticky, como em `/tmp`;
- um link so e seguido quando ele e o diretorio que o contem sao de root e esse
  diretorio nao permite escrita de grupo ou outros, com ou sem sticky. Cada componente
  do destino passa pelas mesmas regras;
- links do proprio usuario sao recusados, inclusive os criados por gerenciadores de
  dotfiles, e tambem link de root dentro de diretorio do usuario;
- o filesystem precisa manter dono e modo: ext2/3/4, xfs, btrfs, f2fs, zfs, bcachefs,
  tmpfs, ramfs, overlay, squashfs ou erofs. NFS, CIFS, 9p e FUSE sao recusados;
- diretorios ausentes sao criados com 0700 a partir do descritor ja verificado.

Nao existe excecao para grupo privado: com umask 002, um `~/.local` em 0775 e recusado.
Nenhuma permissao ou link e reparado automaticamente. Quando o caminho e recusado, a
aba Audit e a tela de acao mostram o motivo e as acoes ficam bloqueadas. Para resolver, retire a escrita
de grupo do ancestral ou use `--audit-file` com um caminho absoluto em disco local,
sem links do usuario. A regra protege contra outro usuario sem privilegios; nao protege
contra root nem contra processos do proprio usuario. Dono nao reconhecido, como em
user namespace, falha fechado.

Linux foi exercitado com fakes e servidor HTTP local. Em Darwin a ausencia de ACL
estendida ainda nao e verificada e, no Windows, a ACL privada tambem nao: nas duas
plataformas o audit falha fechado e bloqueia acoes. Nao ha afirmacao de suporte de
mutacoes nelas. A matriz alvo Kubernetes e 1.34, 1.35 e 1.36; fakes e
HTTP sintetico validam contratos, nao substituem evidencia por versao de servidor.

Nodes sao o unico alvo de escopo cluster: o namespace do alvo e vazio. O PATCH
JSON testa UID e resourceVersion e altera somente `spec.unschedulable`, com os
mesmos bytes no dry-run e no envio. Estado ja igual, em scale ou node, e recusado
com `no_change` antes do dry-run. Conflito dos testes do PATCH e alvo obsoleto.

Todo plano valido consumido deixa um unico desfecho no audit: recusa de politica ou
de confirmacao, cancelamento, expiracao, remocao de plano vencido, encerramento da
sessao ou resultado. `Close` cancela os planos pendentes dentro do mesmo prazo e
nunca muda o desfecho de um Execute em voo. Um
ID inexistente nao gera evento, porque nao ha alvo conhecido. Se o registro da
recusa falhar, o plano continua consumido e novas acoes ficam bloqueadas.

`NotSent` e a unica forma de um backend afirmar que falhou antes da requisicao
mutante, como a leitura interna do restart. Qualquer outro erro de envio continua
`outcome_unknown`, inclusive cancelamento e timeout.

`Dispatch` informa se a requisicao mutante pode ter saido e o resultado gravado no
audit. E a fonte da linha de saida da TUI: sem envio possivel nao ha linha.

Antes de qualquer requisicao, `Observe`, `Prepare` e `Execute` conferem o caminho do
audit. Caminho recusado devolve `audit_failed` sem chamar a API, bloqueia novas acoes
nesta sessao e guarda o motivo fixo em `AuditRefusal`, que a tela mostra com a saida
por `--audit-file` ou, em plataforma sem verificacao, com o aviso de que ela nao ajuda.
Abrir o menu confere sem criar nada; diretorio ausente so nasce quando uma acao e
escolhida. Em somente leitura o caminho nao e tocado. Depois de corrigir o caminho e
preciso reconectar. Um plano consumido enquanto o audit esta recusado nao tem desfecho
gravado, porque nao ha onde gravar, e nada e enviado.

`Observe` faz uma leitura pontual do alvo, sem mutex, e so depois da politica e da
allowlist: em somente leitura nenhuma requisicao sai. `Verify` faz a mesma leitura sem
depender do audit, so para conferir uma operacao ja enviada. `Discard` consome um preview
sem enviar nada e registra o cancelamento. `AuditBlocked` informa a falha de audit
para a tela. `Close` cancela as operacoes e espera ate dois segundos pelo registro
do resultado em andamento.

Exec e port-forward nao passam por `Execute`, que os recusa como `unsupported`.
`StartActive` consome o preview e repete politica, confirmacao, audit, SSAR e
identidade sob o mutex; grava o intent e faz um unico handshake pelo `ActiveBackend`
do transporte. O prazo de dois minutos do preview limita so a autorizacao e o
handshake: `Open` recebe um contexto de inicio com esse prazo e outro de vida, filho
da sessao e nunca do chamador. Depois do handshake o executor grava `started`, solta
o mutex e devolve um `ActiveHandle` com ID, `Cancel` e `Done`; o stream continua fora
do mutex. No maximo cinco acessos ativos por executor; o sexto e recusado antes do
handshake. Nao ha segunda admissao do mesmo preview nem repeticao automatica.

O fim do acesso grava uma fase so com evidencia remota explicita. Exec termina em
`finished` apenas quando o transporte entrega o codigo de saida (`ExitKnown`):
`succeeded` para zero e `remote_failed` para os demais. Port-forward termina em
`finished` apenas quando o transporte confirma listener e conexoes fechados (`Closed`).
Fim limpo sem essa evidencia, erro do stream ou cancelamento local sem confirmacao
gravam `unknown`, sem codigo de saida. `failed` fica para handshake recusado ou que
provadamente nao aconteceu (`NotSent`); outro erro de handshake vira `unknown`.
`ActiveResult.Recorded` diz se a fase final foi gravada, separado do resultado remoto.
O audit registra so o ciclo de vida: nunca argv, stdin, stdout ou payload.

Audit e despacho sao serializados por um mutex proprio: toda gravacao e toda checagem
do audit esperam a secao que vai do intent ao registro final da tentativa, sem soltar o
mutex no meio. Em `Execute` a secao termina com o `result` gravado; em `StartActive`,
com o `started` ou, se o handshake falhou, com a fase `failed` ou `unknown`. O ponto de
linearizacao e a entrada nessa secao: falha de audit vinda de outro stream, de `Observe`
ou de `Execute` acontece antes, e a acao e recusada sem handshake, ou depois do envio
decidido e do seu registro. Assim uma mutacao enviada nunca perde o proprio `result`
porque o fim de outro stream foi gravado (e falhou) entre o envio e o registro. O stream nao segura esse mutex.
O mutex e liberado tambem quando `Send`, `Open` ou o `Auditor` entram em panic e o
chamador recupera: auditoria, checagens e fim de streams seguem. Liberar o mutex nao
torna conhecido o resultado da tentativa interrompida. Em `Execute` ela continua sem
registro final. Panic dentro do proprio `Auditor` (`Record` ou `Check`), antes ou depois de
gravar, deixa a persistencia incerta: o audit fica bloqueado como num `AuditFailed`, e as
proximas acoes e aberturas sao recusadas sem envio; o panic original segue para o chamador.
Panic do transporte ou do relogio nao bloqueia o audit.

Em `StartActive`, se o panic vem depois da admissao e antes de existir stream (no `Open`),
o handle e cancelado, sai das vagas, termina e recebe o registro final `unknown`, porque o
envio pode ter acontecido; o que o `Open` interrompido deixou aberto e responsabilidade do
backend. Se o `Open` ja devolveu o stream (panic no registro de `started`), cancelar nao
prova que ele fechou: o handle continua ocupando a vaga e acompanhado pelo `Wait` do
transporte, o fim e auditado quando acontecer (se o audit nao estiver bloqueado), e o
`Close` espera por ele no prazo de sempre e o relata em `Unfinished` se nao terminou. Em
qualquer caso o panic original segue para o chamador; se o registro `unknown` tambem
entrar em panic, esse segundo panic e contido e o audit fica bloqueado.

Alcance e limites dessa garantia:

- A ordem vale dentro de um executor. Outro executor, ou outro processo, grava no mesmo
  arquivo entre duas linhas da mesma tentativa: o `FileAudit` trava o arquivo (flock) por
  linha, nao pela tentativa inteira. A falha de audit de outro executor tambem nao bloqueia
  este.
- O audit e sincrono e nao tem prazo: uma gravacao ou `Sync` lento ou travado segura o
  mutex, e o cancelamento da sessao nao interrompe essa I/O. Nao ha espera maxima garantida
  para despacho ou auditoria.
- `Close` retorna depois da espera limitada mesmo que operacoes nao tenham terminado; podem
  sobrar operacoes pendentes e registros tardios.
O `Auditor` nunca e chamado em paralelo pelo mesmo executor. Se gravar `started` falhar,
o stream e cancelado e novas acoes ficam bloqueadas.

`Close` cancela os handles pelo contexto da sessao e espera por eles dentro do mesmo
prazo de dois segundos. O handle existe desde antes do `Open`, entao um handshake em
voo conta no limite e e visto pelo `Close` sem depender de o transporte respeitar o
cancelamento. A entrada no conjunto de handles e uma admissao atomica que o `Close`
fecha antes de esperar: depois disso nenhum handle novo entra e nenhum `Open` comeca;
o inicio recusado grava `failed` com `canceled`. Handle que ainda nao terminou no prazo aparece em `Unfinished` e em
`Dispatch` como enviado, `unknown` e nao registrado. Fim e marcacao passam pelo mesmo
lock: a marcacao nunca sobrescreve um fim ja gravado, e um fim gravado depois da
marcacao substitui o `unknown` no `Dispatch`, mantendo o ID em `Unfinished`. Se o
`Open` voltar com stream depois do `Close`, o executor grava `started`, acompanha o
stream ja cancelado ate o fim (normalmente `unknown`) e devolve o handle com erro
`canceled`; sem alegar fechamento. Falha tardia do `Open` grava `failed` ou `unknown`
como antes. Essas gravacoes podem acontecer depois do `Close`, como um `Execute`
preso; o escritor de arquivo trava o diretorio a cada linha, entao nunca intercalam com
as de um executor novo, mas falha no executor antigo nao bloqueia o novo. Quem fecha o
executor deve ler `Unfinished` e o `Dispatch` desses IDs e repassar a falha antes de
descarta-lo: isso e dependencia da integracao antes de habilitar exec e port-forward. O limite
de cinco acessos e por executor, nao por processo. O transporte WebSocket, o terminal e
o port-forward ainda nao existem: sem `ActiveBackend` o executor recusa exec e
port-forward.

A tecla `o` da TUI usa apenas scale, restart, delete, cordon e uncordon. Edit,
exec e port-forward continuam sem handler. No Radar e na Security so age em pod exato
por UID e resourceVersion. O header mostra o modo, a protecao, a
configuracao invalida e o bloqueio por audit independentemente de cores. A demo
continua sintetica e somente leitura.
