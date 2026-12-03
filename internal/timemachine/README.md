# timemachine

Journal local das mudancas observadas, primeira parte (T1) da maquina do tempo descrita em
`.local/docs/specs/maquina-do-tempo.md`, com a primeira fase (G1) do limite global de memoria
de `.local/docs/specs/limite-global-tempo.md`. Pacote puro: sem disco, sem rede, sem goroutines e
sem ligacao com as assinaturas. O hook nos informers e a cobertura por assinatura sao T2;
checkpoint e replay sao T3; disco e T4.

## Projecao antes de guardar

`Journal.Upsert` e `Journal.Delete` recebem o objeto tipado que um informer entregaria e o
projetam antes de qualquer armazenamento. A projecao e uma allowlist por tipo:

| Tipo | Fatos guardados |
| --- | --- |
| Pod | fase, condicao Ready, containers, containers prontos, restarts, fingerprint de imagem |
| Deployment, StatefulSet, DaemonSet | replicas desejadas, prontas, disponiveis, atualizadas, estrategia, pausado, rollout observado, fingerprint de imagem |
| Node | condicao Ready, condicoes de pressao de memoria, disco e PID (cada uma separada), unschedulable, CPU e memoria de capacidade |
| Namespace | fase |

Os fatos sao enums, booleanos, inteiros e um fingerprint de 8 bytes: nenhum `Record` guarda
texto vindo do cluster. Valor fora do enum vira "valor desconhecido", distinto do `Unknown`
reportado pelo Kubernetes, e o texto original e descartado. Cada condicao (Ready e as tres
pressoes de Node) distingue ausente, True, False, `Unknown` reportado e valor desconhecido.

O fingerprint de imagem e HMAC com chave aleatoria por journal, que nunca sai do processo;
serve apenas para dizer "imagem mudou (valor omitido)". A entrada do HMAC e o conjunto de
triplas grupo, nome do container e imagem, com grupo init, sidecar (init com
`restartPolicy: Always`), regular ou efemero, em ordem canonica por nome e imagem dentro do
grupo. So reordenar containers nao muda o fingerprint; trocar imagens entre containers,
renomear ou mudar de grupo muda. A ordem entre init containers nao entra.

O trabalho da projecao e limitado e ela nunca copia o objeto: no maximo 256 containers
percorridos (init, normais e efemeros), 256 status de container, 32 condicoes, 64 imagens no
HMAC, 4 KiB por imagem e 253 bytes por nome de container. Passar de qualquer limite marca
`OmitTruncated` e um bit da origem do corte: `OmitCutConditions`, `OmitCutStatuses` ou
`OmitCutImages`. Com status alem do limite, containers prontos e restarts ficam sem valor
em vez de uma soma parcial. Truncado nunca vira "nenhuma" nem recuperacao: se qualquer
lado do diff cortou a origem de um campo e o campo nao foi lido (condicao ausente,
contagem sem valor, ou a imagem), ele aparece como "mudanca nao determinada (alem do
limite de projecao)", inclusive quando os dois lados tem o mesmo valor. Campo lido antes
do limite mantem o valor real, e um corte de outra origem nao o afeta. A observacao truncada nunca e descartada como duplicata, porque uma
mudanca alem do limite nao aparece nos fatos.

Fica de fora, sempre: Secret (recusado pelo tipo, inclusive como metadados parciais,
unstructured ou tombstone, antes de ler qualquer campo), ConfigMap, Event, Service e todo
tipo fora da tabela ("tipo sem projecao historica"), labels, annotations, managedFields,
env e envFrom, comandos e argumentos, probes, volumes, mensagens e reasons, enderecos,
imagens em texto, selectors e owners. `Record.Omitted` diz quais dessas categorias
existiam no objeto e foram descartadas, para a tela dizer "nao registrado por privacidade"
em vez de "sem alteracao". Recusas so incrementam contadores em `Usage`.

## Identidade e ordem

A identidade e o UID: cada UID recebe um `ObjectID` aleatorio de 16 bytes. A tabela UID para
objeto e propria, com enderecamento aberto em degraus de capacidade (256 ate 1M entradas) e
hash SipHash-2-4 com chave aleatoria por sessao, para que colisoes nao possam ser escolhidas
por quem controla o UID. A tabela cresce ao passar de meia carga, contando os marcadores de
remocao. Toda fase da tabela tem o mesmo teto de trabalho: busca, insercao, remocao e cada
entrada copiada no rehash sondam no maximo 64 posicoes (a meia carga a sonda medida fica abaixo
de 30). Passar disso conta colisao; na insercao forca o degrau seguinte, e no rehash o degrau
tentado e abandonado sem tocar a tabela antiga, que segue valendo, e o seguinte e tentado ate o
ultimo. Um rehash custa no maximo as entradas vivas vezes 64 sondas por degrau tentado, e sao
no maximo 13 degraus. Crescer reserva o degrau novo inteiro enquanto o velho ainda existe, e
cada degrau, inclusive um tentado e abandonado, continua cobrado ate o coletor de fato
libera-lo; uma tabela com menos de um quarto viva refaz o mesmo degrau. Sem reserva, ou sem
degrau que caiba, o objeto novo nao entra e a gravacao pausa (falha fechada). Mesmo nome com
UID novo e outro objeto; o mesmo UID visto de novo depois do delete recomeca como primeira
observacao. UID vazio, longo ou com caractere de controle e recusado. O mapa UID para
`ObjectID` e o nome `namespace/nome` ficam so em memoria, fora dos registros, e sao
clonados ao guardar para nao prender o buffer de origem; nome invalido vira alias como
`Pod#3`. A ordem e a `Seq` local de recebimento, nao a ordem do apiserver;
o resourceVersion nao e guardado nem comparado. Observacao com os mesmos fatos e omissoes
do registro anterior do objeto nao gera registro. Tombstone sem identidade completa (sem
objeto, nil tipado, sem metadados ou com UID invalido) gera `OpGap`, nunca um delete
inferido. Tombstone de tipo fora da allowlist com metadados e descartado e contado em
`Unsupported`, como qualquer tipo sem projecao.

## Livro de memoria

Toda memoria do historico e reservada antes de alocar num unico livro por processo (`Ledger`,
64 MiB) com um sub-livro por sessao (`Account`); a soma das sessoes nunca passa do teto. O
livro e criado uma vez por processo e `NewJournal` sempre usa esse livro: a API nao cria,
recebe nem devolve outro livro, e `ProcessUsage` mostra o uso do processo. So os testes do
pacote abrem livros menores. Ate 1 MiB do teto fica reservado desde a criacao como verba de medicao: nao e
tolerancia acima do teto, e o que as classes podem reservar e o restante. `Reserve` devolve
uma reserva que `Commit` efetiva e `Rollback` desfaz; a reserva de varias classes e atomica,
e custo negativo, soma com overflow ou acima do que resta e recusada sem mudar o livro. As
classes da G1 sao registros, objetos, identidade, leitura, consumidores, trabalho, perda e
medicao.

O que entra:

| Classe | Conteudo | Quando |
| --- | --- | --- |
| registros | blocos de 256 `Record` e o indice de blocos | bloco inteiro antes de alocar; indice na abertura |
| objetos | blocos de 64 objetos de tamanho fixo (UID e nome em arrays, sem string) e o indice | bloco inteiro antes de alocar |
| identidade | degrau da tabela, os dois durante o rehash | antes de crescer |
| leitura | os 2 slots de leitura com as paginas A e B | na abertura |
| consumidores | cada consumidor, seu buffer de render e de serializacao e cada emprestimo aberto | no registro e a cada `Open` |
| trabalho | o escritor unico: estado do journal, conta da sessao, closures da tabela, rascunho da projecao e HMAC reutilizado | antes de criar a sessao |
| perda | bloco reservado para o registro de pausa | na abertura |

O custo cobrado e o que o alocador entrega: os blocos tem tamanho exato de uma classe do
alocador (registro de 128 bytes, objeto de 512) e o resto e arredondado para a classe ou a
pagina. Um teste compara o cobrado com o alocado de fato.

Nada volta ao livro antes de o coletor liberar a memoria. Cada alocacao que pode sobreviver a
uma chamada (blocos de registros e de objetos, indices, degraus da tabela, slots, o journal,
cada consumidor, seu buffer e cada emprestimo) fica presa a um `runtime.AddCleanup` desde que
e criada e so e descontada quando o coletor a libera, mesmo depois do `Close` da sessao ou do
consumidor. O proprio `AddCleanup` aloca no heap (cerca de 40 bytes, medidos por teste); cada
alocacao presa e cobrada com mais 64 bytes por isso. Quem guarda um buffer, um consumidor ou um emprestimo mantem a cobranca e, se
insistir, esgota o livro; um journal abandonado sem `Close` devolve tudo quando e coletado. O
buffer tem no minimo 16 bytes para nao cair no alocador de objetos minusculos, onde o cleanup
nao tem prazo. A projecao no escritor nao aloca
(teste com `AllocsPerRun`), so le a origem e nunca guarda referencia a ela.

No teto a observacao nao entra e nada e apagado ou compactado: a sessao pausa com horario e
motivo (orcamento, tabela de identidade no limite, aguardando liberar o historico anterior,
encerrada), grava um registro de pausa no bloco reservado para perda e conta o que descarta
por tipo em contadores saturantes de classe fixa. Pausado fica pausado: na G1 nao ha
retomada. `Usage` traz saldo por classe, pico, aviso a partir de 80 por cento e o estado de
encerramento.

`Close` encerra a sessao: espera se outra sessao do mesmo livro ainda esta encerrando (uma por
vez), para de gravar, solta blocos, indices, tabela e slots, fecha os emprestimos com prazo de
5 s, derruba os consumidores registrados e espera ate 1 s o coletor liberar o historico; o que
ainda nao foi liberado segue cobrado ate ser. O journal, os consumidores e os emprestimos que
o chamador ainda guarda continuam cobrados como alcas, sem prender o historico: um emprestimo
devolvido perde o ponteiro para o slot. Um leitor preso alem do prazo faz `Close` responder
`ErrRetention` e a memoria continua cobrada ate ele terminar; ai o encerramento termina
sozinho, sem esperar o coletor na pilha do leitor. Uma sessao nova sem espaco para as reservas
fixas comeca pausada, aguardando; sem espaco nem para a propria alca, nao e criada
(`ErrLedgerFull`).

## Leitura por emprestimo

Nao ha API que devolva fatia, ponteiro ou string apontando para o journal. Um consumidor
registrado (`Journal.Register`, no maximo 4 por sessao, com linhas, largura e serializacao
maximas, cobradas no registro) abre um emprestimo (`Consumer.Open`) num dos 2 slots da sessao; sem slot livre,
`ErrReaders`, sem alocar. `ReadLease.Read(ctx, req, fn)` preenche as paginas A e B do slot
(no maximo 64 linhas cada, da mais nova para a mais antiga, antes do cursor) e chama `fn`
com uma `View` valida so durante a funcao. A `View` e um valor, nao uma alocacao: guardar
milhares delas nao aloca nada no pacote, e ela alcanca o slot so pelo emprestimo, que o solta
ao ser devolvido. `Read` nao aloca (teste com `AllocsPerRun`, com diff). Cada linha (`Row`) e um valor de tamanho fixo sem
ponteiros: horario em nanossegundos, enums, valores tipados do diff e o rotulo copiado para
um array. Copiar uma linha nao prende nada do journal, e um nome alterado depois nao a muda.
A geracao do slot muda ao fim de cada emprestimo e quando o slot e devolvido, entao nenhuma
geracao entregue a uma `View` se repete, e uma `View` guardada depois disso responde vazia, inclusive lida de outra goroutine; em teste o slot e envenenado ao fim
de cada emprestimo. `Close` do emprestimo e idempotente, espera a leitura em curso e limpa o
slot antes de devolve-lo. O consumidor tem no maximo uma mensagem em voo (geracao e cursor),
e a mais nova substitui a anterior. O texto do diff e gerado no desenho, a partir dos valores
tipados.

Registros com mais de 24 h (`QueryHorizon`) nao sao lidos. O horizonte e calculado no
relogio da sessao a cada leitura e a cada acesso da `View`, entao um leitor preso perde as
linhas que passam do horizonte durante a leitura. O horizonte so avanca: um relogio que volta
nao traz de volta o que ja expirou. A leitura para no primeiro registro expirado, da mais nova
para a mais antiga, e nunca pula por cima dele: se o relogio recuou enquanto se gravava, um
registro mais antigo com horario maior fica escondido junto. Nada alem do horizonte aparece nem como valor anterior: o
diff de uma linha recente cujo registro anterior ja passou do horizonte vira "anterior fora do
horizonte de 24 h, sem valor anterior", sem campos, sem "primeira observacao" e sem revelar se
o anterior era uma remocao; a checagem e refeita a cada acesso da `View`, entao um diff aberto
perde os valores quando o anterior expira durante a leitura, e a copia entregue nunca leva o
horario do anterior. O escritor tambem nao deduplica contra um registro expirado: uma
observacao igual ao ultimo registro alem do horizonte e gravada de novo, para que a presenca de
uma linha nao revele se o valor mudou. Uma linha ja copiada pelo consumidor antes de expirar nao
pode ser revogada. O horizonte esconde, nao libera: a memoria continua cobrada ate o
encerramento.

O horizonte esconde tambem os agregados. `Usage.Records` e `Usage.Objects` contam so os
registros dentro das 24 h e os objetos com algum registro nelas, pela mesma regra da leitura;
as recusas (`Forbidden`, `Unsupported`, `Invalid`) e as perdas (`Dropped`, `DroppedBy`) sao
contadas por hora, em 25 caixas, e so entram as horas que comecaram dentro do horizonte, entao
esses totais cobrem as horas inteiras que comecaram nas ultimas 24 h (de 23 a 24 h de eventos, nao uma contagem exata das ultimas 24 h) e nunca vao alem; um evento sob relogio recuado cai
na hora mais nova ja vista, nunca numa hora expirada. O numero de sequencia (`Row.Seq`, usado
como cursor em `Page.Before`) e opaco: cada sessao sorteia uma origem entre 2^32 e 2^62, entao
a sequencia mantem a ordem e a diferenca entre linhas visiveis, mas nao revela quantos registros
vieram antes da primeira linha visivel. A contagem visivel e refeita, sob o lock do journal,
so quando chega registro novo ou quando o registro mais antigo visivel expira; o custo e linear
nos registros visiveis e nos objetos. O que ainda sobrevive ao horizonte, e por que:

- Volume de memoria: `Usage.Used`, `Usage.Peak`, `Usage.Classes` e `Usage.Warning` incluem
  registros, objetos e identidades alem das 24 h, porque nesta fase o horizonte esconde mas nao
  libera. Mostram volume aproximado da atividade anterior (nao valores nem contagens exatas). O
  rodape da UI deixou de mostrar memoria ate a G2; a API do pacote ainda devolve esses numeros,
  e quem os exibir revela esse volume.
- Pausa: `Usage.Paused`, `Usage.Reason` e `Usage.PausedAt` sao o estado atual da gravacao. Uma
  pausa dura ate o encerramento, entao `PausedAt` pode ser mais antigo que 24 h; o rodape mostra
  so a hora do dia ("Gravacao pausada ... as HH:MM:SS"), sem data. O registro de pausa no
  historico segue o horizonte como qualquer registro.
- `Usage.Synthetic` e `Usage.Retaining` sao estado da sessao, sem informacao de registros.

A garantia cobre a API do pacote e os consumidores registrados. Codigo do mesmo processo
ainda pode copiar o que le; copia fora dos consumidores e defeito do chamador.

## Medicao

`TestHistoryMemoryStaysWithinTheLedger` roda, no build normal, dois subprocessos do binario de
teste por repeticao (5 repeticoes, tetos de 8 e 64 MiB, `GOGC=1` so neles): controle com a
mesma carga e a mesma projecao mas sem nada do historico, e historico com livro, journal, os 2
slots ocupados e dois consumidores. Os dois tiram a base do heap vivo antes de criar qualquer
coisa do historico, com o mesmo gerador e o mesmo projetor ja criados, entao livro, journal,
slots, consumidores e emprestimos entram no incremental e ficam vivos ate o fim. A carga e
deterministica, com UID, namespace e nome no tamanho maximo, pods com 64 imagens de 4 KiB e 32
condicoes, atualizacoes, delete e recriacao, ate a pausa e mais 4096 passos depois dela.

A cada 512 passos os dois processos forcam um GC e registram o heap vivo no mesmo passo; o
historico registra tambem o livro naquele instante. O incremental de cada ponto e o do
historico menos a media dos controles no mesmo ponto, cada um contra a propria base. Falha se
o livro passar do teto, se a carga nao chegar a pausa, se o incremental final ou de qualquer
ponto passar do teto, se em qualquer ponto o heap vivo incremental passar do livro daquele
ponto em mais que a verba de medicao, ou, fechado, se os controles variarem entre si mais que a
verba no fim ou em algum ponto.

Pico (secao 9.3 do desenho): os dois processos rodam com o mesmo `GOGC=1`, a mesma carga e os
mesmos pontos de amostragem, e leem `runtime/metrics` sem forcar GC. Cada leitura cai num ponto
logico com o mesmo indice nos dois processos: o passo (antes de cada passo), o instante antes
do GC forcado de cada ponto e o instante depois dele, onde ficam as leituras dos consumidores.
O historico le tambem antes e depois de cada rehash da tabela (`tableProbe`, uma funcao vazia
fora da medicao), entao a tabela velha e a nova estao vivas na amostra. Sao dois instrumentos,
sem chamar um do outro: `/memory/classes/heap/objects:bytes` (objetos, incluindo lixo ainda nao
varrido) e `/gc/heap/live:bytes` (heap vivo marcado no ultimo ciclo). Para cada um, a base e
lida antes de qualquer coisa do historico; o historico guarda em cada ponto o maior valor acima
do livro daquele instante, e o controle guarda o menor valor no mesmo ponto. O gate compara
cada ponto do historico com o menor valor do controle naquele ponto entre as 5 repeticoes,
nunca com um pico do controle em outro instante, e falha se o historico passar do livro do
instante (que inclui a verba de 1 MiB). Amostras do historico sem par no controle (rehash
dentro de um passo) sao comparadas com o menor entre o controle no inicio daquele passo e o
controle na proxima amostra depois dele. Falha fechada (inconclusiva) se os controles variarem entre si, no fim, num ponto depois do
coletor ou num mesmo ponto amostrado, mais que a verba. A verba e os instrumentos sao fixos; uma
rodada inconclusiva (as 5 repeticoes de historico e controle) se repete inteira, ate 3 rodadas
ao todo, cada repeticao registrada no log, e 3 inconclusivas seguidas falham. Uma falha de gate
nunca se repete, e se a mesma rodada tiver falha de gate e ruido, vale a falha de gate. Cada
fase de cada ponto (passo, antes e depois do GC forcado, inclusive o primeiro e o ultimo ponto)
e amostrada nos dois processos; uma amostra ausente, de tipo errado, fora da faixa ou deixada no
valor inicial, ou um numero de passos e pontos diferente do esperado, e falha de gate, nunca
inconclusivo. Cada tentativa (resultado, motivo, ruido dos controles e margens de cada
historico) e gravada, com ou sem `-v`, numa linha JSON em `$LAZYKUBE_TM_EVIDENCE/<teste>.jsonl`
(sem a variavel, num diretorio temporario do teste). Toda falha dentro da tentativa (filho que
sai com erro, saida sem medicao, com duas, JSON invalido ou truncado, passos ou pontos
divergentes entre historico e controle) vira falha de gate com motivo, e a linha e gravada
antes de o teste falhar; uma tentativa interrompida por `t.Fatal` ou panic tambem deixa sua
linha, gravada num `defer`, e o panic segue depois. Se a propria evidencia nao puder ser
gravada, a falha sai pela saida do teste (`-json` no CI), a rodada falha e nao se repete. No CI a medicao roda com `-json`, e a saida e os arquivos de
evidencia sao publicados como artifact com o SHA do commit revisado (em pull request, o head
do PR, nao o merge), por 30 dias, mesmo quando o passo falha; antes,
um passo confere que existem a saida `-json` e um `.jsonl` por teto, cada linha com tentativa e
resultado, e falha se faltar algum. Com um temporario fora do livro de 2 MiB, 1,5 MiB e 1,25 MiB num
Upsert, uma copia temporaria da tabela no rehash, ou 96 KiB fora do livro vivos de um passo ao
seguinte a cada 64 passos (que o gate anterior, contra o pico global do controle, deixava
passar), a medicao falha. Os pontos e as amostras sao amostras: provam a memoria naqueles
instantes, nao entre eles; entre amostras vale a reserva antes de alocar, e um temporario que
nasce e morre entre duas amostras sem um
ciclo do coletor no meio nao e visto. RSS (`VmRSS`,
`VmHWM`) e so registrado no Linux; nao ha gate de RSS e nao ha medida de RSS em Darwin e
Windows. Sob `-race` a medicao e pulada: o detector muda tamanhos e memoria, e os testes de
concorrencia rodam la.

## Demo e lista de mudancas

A leitura devolve as ultimas mudancas, da mais nova para a mais antiga, com o diff apenas
dos campos do tipo. A mudanca e decidida pelos valores exatos, nunca pelo texto
formatado, e os formatos nao perdem informacao: memoria na maior unidade binaria que divide o
valor (`8193Mi`, `8Gi`, ou bytes), CPU em cores ou millicores, contagens inteiras, e
"sem valor" so para o -1 de ausencia. Um byte ou um millicore de diferenca aparece. `NewDemo` monta um journal sintetico com horarios fixos:
escala, troca de imagem, restarts, pressao de no, delete e recriacao com o mesmo nome,
fase fora do enum, tombstone sem identidade e uma Secret recusada. `ui.RecentChanges`
desenha essas linhas; ela ainda nao esta ligada a nenhuma tela.

## Limites

Projecao reduz exposicao mas nao prova ausencia de segredo em campo permitido: numeros,
contagens e capacidades ainda revelam a operacao do cluster, e o nome em memoria pode ser
sensivel. Em 2026-12-02 o usuario decidiu permitir esses metadados, inclusive nomes e
imagens, nunca Secret; a decisao nao amplia a allowlist acima. Nada aqui grava em disco,
assina informers, calcula topologia ou faz replay; disco privado com ACL por plataforma,
retencao de 24h e apagar ou desligar continuam nas fases seguintes.

O limite global ainda nao libera dados reais: a G1 nao tem hook, fila nem trabalhadores do
hook (G2), e os consumidores sao simulados; a TUI e o desktop reais precisam se registrar e
ser medidos na mesma carga antes da T2. Nao existe estado de replay por slot (o diff usa o
registro anterior do proprio journal; a classe entra com o replay na G3), nem liberacao da
memoria de registros com mais de 24 h, checkpoint ou retomada depois da pausa. O teto e de heap incremental do historico, nao
de RSS nem do processo.
