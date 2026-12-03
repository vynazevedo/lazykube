# Diagnostico de aplicacao (appdiag)

Motor puro do diagnostico. `Analyze(ctx, Input, now)` recebe objetos ja lidos e
devolve um `Report` com o caminho admissao, agendamento, pods, probes, rollout e
rede, as condicoes de HPA e PDB, as rotas e uma timeline. O pacote nao faz I/O,
nao le cluster, nao assina informers e nao depende de client-go. Todo texto vindo
do cluster e sanitizado e limitado antes de entrar no relatorio.

## Copias da mesma identidade

A identidade de um objeto e o UID ou, sem UID, namespace/nome. Para container, e o
nome dentro do pod; para evento, o UID; para rota, o titulo. Uma identidade entra
no relatorio quando qualquer uma das suas copias esta associada ao alvo (dono,
namespace, alvo do HPA, objeto envolvido do evento). O filtro de associacao nunca
escolhe uma copia.

- Copias com conteudo identico contam uma vez.
- Copias com conteudo conflitante sao avaliadas por vistas (`views` e `plan` em
  `views.go`).

### Regra das vistas

As copias de cada identidade sao ordenadas pela serializacao deterministica do
conteudo. A vista `i` contem a copia `i mod n` de cada identidade, onde `n` e o
numero de copias distintas daquela identidade. O numero de vistas e o maior `n`
entre todas as identidades. A copia do controlador participa da mesma regra, venha
ela em `Controller` ou em `Jobs`. Containers conflitantes expandem a copia do pod em
variantes, uma por copia de container.

Cada vista e normalizada e avaliada sozinha. Na juncao, cada elo assume o pior
estado entre as vistas avaliadas (quebrado, drenando, atencao, indeterminado,
pronto, nesta ordem), com empate decidido pela vista de menor indice. A evidencia
e a uniao das vistas, a cobertura e a pior, e cada rota e a timeline seguem a
mesma regra. Depois, cada elo que consome um objeto conflitante recebe as versoes
como evidencia ("copia i de n", com os campos que divergem), cobertura parcial, e
pronto vira indeterminado.

O resultado e o pior estado das vistas avaliadas, nao de todas as combinacoes
possiveis de versoes conflitantes. A vista `i` pareia a copia `i` de um objeto com
a copia `i` dos outros; o produto cartesiano nao e gerado.

### Caso que fica de fora

Duas identidades com duas copias cada geram as combinacoes (0,0) e (1,1), nunca
(0,1) e (1,0). Exemplo da revisao: o ReplicaSet `rs-5` com duas versoes,
`OwnerUID=dep-1` e `OwnerUID=other-controller`, e o pod `uid-api-a` com duas
versoes, uma saudavel e outra nao Ready com `CrashLoopBackOff`. Se a vista que tem
o ReplicaSet do alvo tiver o pod saudavel, e a vista que tem o pod em falha tiver o
ReplicaSet de outro controlador, o elo Pods sai em atencao com cobertura parcial, e
nao quebrado, embora a combinacao do ReplicaSet do alvo com o pod em falha exista
nos dados. O mesmo vale para duas versoes de um evento de probe combinadas com duas
representacoes do mesmo container.

### Por que e raro

O cache do client-go guarda um objeto por chave namespace/nome e a listagem devolve
uma entrada por chave. Uma entrada montada com uma unica listagem de cada informer
nao traz duas versoes do mesmo objeto. O caso exige copias de duas identidades
diferentes ao mesmo tempo, o que so aparece se o adaptador concatenar snapshots,
misturar GET com listagem ou misturar caches ou historico com estado atual. O
adaptador deve entregar uma observacao por identidade.

### Fontes com e sem leitura atual

Cada fonte da entrada (controlador, ReplicaSets, Jobs, pods, eventos, HPA, PDB,
quota, LimitRange e rede) cai em um de dois grupos pela cobertura:

- **Com leitura atual** (completa, parcial ou coletando): os fatos sao do estado
  atual, ainda que incompletos. Falha observada pode deixar o elo quebrado, drenando
  ou em atencao, com a ressalva "Cobertura parcial; pode haver outros bloqueios" no
  veredito. Pronto exige cobertura completa, e lista incompleta nunca prova ausencia.
- **Sem leitura atual** (desligada, desatualizada, desconhecida, nao servida ou
  negada, e qualquer valor fora do enum, que vira desconhecida): os fatos dela sao
  postos de lado antes de qualquer avaliacao. Nao produzem quebrado, drenando,
  atencao nem pronto, nao provam ausencia e nao entram em rotas, timeline nem
  conflitos. O elo fica indeterminado e recebe, como primeira evidencia, "N fatos
  retidos de <fonte> ignorados: cobertura <X>, nao autoritativa." (regra
  `fonte-nao-autoritativa`).

Descartar fatos nunca vira "nao aplicavel" nem "nenhum". Nao aplicavel so vem da
natureza do alvo (pod isolado nao tem admissao nem rollout, HPA so vale para
Deployment e StatefulSet, Job e CronJob sem relatorio de rede carregado nao tem
rota) ou de uma fonte com leitura atual. Se a quarentena descartou o relatorio de
rede de um Job ou CronJob, o elo Rede fica indeterminado com a evidencia do
descarte.

A associacao de pods depende do dono: para Deployment, a cobertura dos pods e a pior
entre pods e ReplicaSets; para CronJob, entre pods e Jobs. Sem leitura atual do
dono, nenhum pod e associado e o elo Pods fica indeterminado, nunca "0/N
observados".

`CoverageDisabled` marca uma fonte que o app decidiu nao ler (por politica ou porque
a versao nao le essa fonte). Nao e ausencia, negacao nem erro do servidor. Na ordem
de pior cobertura ela fica depois de completa, parcial, coletando e desatualizada,
e antes de desconhecida, nao servida e negada.

### O que e garantido

- Objeto com copias conflitantes nunca deixa um elo pronto: pronto vira
  indeterminado.
- Toda versao conflitante entra na evidencia do elo, e a evidencia de todas as
  vistas e preservada, sujeita ao teto de evidencia, que marca o relatorio como
  parcial.
- Elo com conflito tem cobertura parcial, e o veredito carrega a ressalva.
- Para um unico objeto conflitante, o estado do elo e a pior gravidade entre as
  copias, qualquer que seja a ordem ou o campo onde cada copia chegou.
- O relatorio nao depende da ordem da entrada.

### Custo

Sem conflito ha uma vista e o custo e o de uma avaliacao. Com conflito, o custo e
linear no numero de copias da maior identidade: vistas vezes uma avaliacao. Os
grupos sao montados uma vez; cada vista so escolhe copias e normaliza. Nao ha teto
de vistas, para nao esconder copias.

## Responsabilidades do D2

- Normalizacao canonica das quantidades de ResourceQuota antes de entregar `Hard`
  e `Used`. O motor compara as strings como vieram; `1` e `1000m` nao sao iguais
  para ele.
- Namespace de HPA, PDB, ResourceQuota e LimitRange. O DTO nao traz o namespace
  desses tipos; o adaptador deve entregar somente objetos do namespace do alvo, e a
  identidade por nome depende disso.
- Isolamento de sessao: as fontes e o relatorio pertencem a uma sessao (contexto,
  namespace e geracao); ao trocar de sessao, nada da anterior pode entrar na
  entrada nova.
- Uma observacao por identidade em cada lista, sem concatenar snapshots.
- Permissoes somente de leitura para os tipos lidos, sem ler Secrets.
