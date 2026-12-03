# Topologia viva (topology)

Motor puro do grafo de uma aplicacao para a tela de topologia do app desktop (N3).
`Build(ctx, Input, now)` recebe o que ja foi lido e devolve um `Graph` com nos e
arestas tipados e um layout logico em colunas. O pacote nao faz I/O, nao depende de
client-go, Wails ou tela, e nao le valores de Secret.

## Entrada

- `App`: a mesma `appdiag.Input` do diagnostico (controlador, ReplicaSets, pods,
  eventos, HPAs, PDBs, quotas). `App.Network` e ignorado e recalculado.
- `Network`: o `netpath.Graph` ja projetado (Services, EndpointSlices, Ingresses,
  IngressClasses, NetworkPolicies, pods e nodes).
- `Labels`: labels do template do workload, para o netpath.
- `Specs`: por pod, `spec.nodeName` e os nomes de ConfigMaps, Secrets e PVCs
  referenciados. Ate 64 nomes distintos de cada tipo por pod, escolhidos sobre a
  lista inteira ordenada; acima disso o grafo fica `Partial` e `Truncated`. Lista com
  mais de 256 entradas de um tipo e recusada inteira: nada daquele tipo e desenhado
  para o pod e a fonte do tipo fica desconhecida. A cobertura de `SpecSource` entra na cobertura das
  fontes de Node, ConfigMap, Secret e PVC: sem specs completas, nao se sabe o que
  falta.
- `ConfigMaps`, `Secrets`, `Claims`: somente metadados (namespace, nome, UID,
  resourceVersion e, no PVC, a fase). Secret nunca tem conteudo no DTO.

## Admissao da entrada

O alvo e validado antes de tudo: tipo Deployment, StatefulSet, DaemonSet ou Pod,
namespace e nome no contrato abaixo, UID e resourceVersion validos. Alvo invalido
devolve um grafo com um so no indeterminado, sem UID, sem arestas, `Partial` e a
lacuna "alvo fora do contrato de identidade"; netpath e appdiag nem rodam. O
controlador (e o anterior) passa pelo mesmo contrato e pelo teto de tamanho;
invalido e descartado e o workload vira o no indeterminado da associacao.

Antes de qualquer outro trabalho, `Build` filtra cada lista pelo namespace do alvo (nodes
e IngressClasses nao tem namespace) e valida a identidade de cada item: nome nao
vazio, ate 253 bytes (namespace ate 63), UID ate 128 bytes, sem espaco, controle,
formatacao Unicode, `/` ou `:` (o que tambem o mantem igual ao texto sanitizado). Item fora do
contrato e descartado e conta como lacuna; o grafo fica `Partial` e a fonte daquele
tipo cai para parcial, entao nada e dado como ausente por causa de um item
descartado (ConfigMap, Secret, PVC e node ausentes viram indeterminados, nao
quebrados). Linha de rede descartada vira uma linha sem conteudo no conjunto do
netpath, que assim tambem deixa de afirmar ausencia; ela nao vira no. Nome de
referencia de pod fora do contrato rebaixa a fonte do tipo para parcial. O rebaixamento
das referencias de todas as specs e calculado antes de montar qualquer no, e cada
ConfigMap, Secret e PVC e montado com a pior entre a cobertura declarada e a
rebaixada; a ordem das specs nao muda o resultado. Toda lista que
entra em appdiag ou netpath passa por aqui, inclusive eventos, Jobs, quotas e
LimitRanges.

Tamanho tambem faz parte do contrato. Cada item e medido por uma caminhada limitada
que calcula um teto do JSON que `encoding/json` produziria: cada rune de string conta
o seu escape (controle, `<`, `>`, `&`, U+2028, U+2029 e byte invalido valem 6; aspas e
barra valem 2), mais nomes de campo, separadores, numeros e `time.Time`. A caminhada
confere o teto a cada byte de string, ASCII ou nao, e a cada elemento de slice, mapa
e struct; aninhamento acima de 64 niveis e recusado. Ela para ao passar de
`MaxItemBytes` (64 KiB) e devolve "infinito", entao o trabalho por item fica perto de
64 KiB qualquer que seja a entrada; item assim e descartado sem ser serializado. O
trabalho de cada item medido, admitido ou descartado, entra na soma, que tem teto de
`MaxInputBytes` (64 MiB); lista com mais de `MaxInputRows` itens no namespace ou que
estoura a soma nao e lida: a fonte vira desconhecida e o grafo fica `Partial` e
`Truncated`. Cobertura fora do enum, revisao de fonte fora do contrato e estado de
lista do netpath desconhecido viram desconhecidos, com lacuna. A admissao consulta o
contexto a cada 256 itens, inclusive ao contar e ao serializar.

O ID de um no e `kind|namespace|identidade`, cada parte com `strconv.QuoteToASCII`
sobre o valor bruto. O escape e reversivel, entao identidades distintas nunca
compartilham ID; grupos usam `grupo|tipo`, que nunca comeca com aspas. O ID serve
para desenhar e ligar arestas, nao para autorizar acao.

## Fontes sem leitura atual

Logo depois de validar o enum de cada fonte, e antes de inspecionar qualquer linha,
a admissao aplica a mesma quarentena do appdiag. Fonte desligada, desatualizada,
desconhecida, nao servida ou negada tem os fatos postos de lado: controlador e
anterior, ReplicaSets, Jobs, pods, eventos, HPAs, PDBs, quotas, LimitRanges, specs
de pod, ConfigMaps, Secrets e PVCs. Na fonte de rede, as linhas de todos os
conjuntos saem, e conjunto conhecido passa a desconhecido; negado e ausente pelo
catalogo ficam como estao.

A mesma regra vale por conjunto de rede (Services, EndpointSlices, Ingresses,
IngressClasses, NetworkPolicies, pods da rede e Nodes), mesmo com a fonte de rede
agregada atual. So mantem linhas o conjunto conhecido ou o desconhecido marcado
`Current`, que representa uma leitura atual parcial ou coletando. Negado, ausente
e desconhecido sem `Current` tem as linhas postas de lado antes da admissao, com
a lacuna da cobertura do conjunto. Como `Current` vale falso por padrao, quem nao
informa a origem falha fechado. `liveinput.Verdict.NetworkSet` monta o conjunto
ja com essa marca.

- Nenhum no ou aresta e montado a partir desses fatos, entao nada fica quebrado,
  em atencao ou pronto por eles, e nada prova ausencia.
- Para cada fonte com fatos descartados, o grafo fica parcial e ganha a lacuna
  "N fatos retidos de <fonte> ignorados: cobertura X, nao autoritativa".
- A cobertura dos pods herda a dos ReplicaSets quando o alvo e um Deployment e os
  ReplicaSets nao tem leitura atual (CronJob nao e alvo da topologia). Pods associados so por um dono
  nao autoritativo nunca ficam prontos nem dados como ausentes.
- Nos nao lidos (controlador, pod alvo, node, ConfigMap, Secret, PVC) mantem a
  cobertura da fonte quando ela nao tem leitura atual, inclusive desligada. Com
  leitura parcial ou coletando ficam desconhecidos.
- Descarte nunca vira "nao aplicavel".

## Estado do grafo

`Graph.State` e o pior estado dos nos, com uma excecao: grafo parcial nunca e
pronto. Parcial e pronto, ou parcial e indeterminado, vira indeterminado com
`Graph.Reason`, que diz o porque:

- o elo de rede do diagnostico, quando ele nao esta pronto nem e nao aplicavel e
  nenhum no o carrega (por exemplo, Services negados sem linhas). Esse elo tambem
  entra nas lacunas, como "elo de rede indeterminado: Service com cobertura
  negada", para nunca ficar so na flag;
- senao, a primeira fonte sem cobertura completa;
- senao, a primeira lacuna.

Estado pior que indeterminado (atencao, drenando, quebrado) vem de fato observado
e fica, sem motivo de grafo.

## Orcamento de trabalho

Os limites de saida nao bastam contra entrada densa, entao o trabalho e cobrado
antes de crescer: pares seletor e pod de Services e PDBs (cobrados por grupo de
copias, antes de avaliar qualquer copia), referencias de pod, bytes serializados para
comparar copias (`maxDumpBytes`, 8 MiB, cobrados pelo teto do JSON antes de serializar e gastos em ordem
de identidade, nunca de chegada), copias por identidade
(`maxCopies`), nos e arestas intermediarios (16 vezes os limites de saida). Ao
esgotar, a fase para de forma deterministica e o grafo fica `Partial` e `Truncated`
com a lacuna "orcamento de trabalho esgotado em ...". Copias acima do teto nao sao
comparadas: contam todas como conflitantes, e os campos exibidos (nome, UID, RV,
geracao, estado, cobertura e texto) saem de uma ordem total sobre esses mesmos campos,
entao a ordem de chegada nunca muda o que aparece. O contexto e consultado a cada 256
passos em todas as fases.

## Estado sem algoritmo duplicado

`Build` chama `netpath.AccessContext` com o grafo de rede e `appdiag.Analyze` com a
entrada da aplicacao, e deriva o estado de cada no dessas duas saidas:

- Workload: estado do elo Rollout, piorado por qualquer elo que cite o UID dele.
- ReplicaSet: prontas sobre desejadas, piorado pelos elos que citam o UID.
- Pod: fase e Ready (Terminating vira drenando), piorado pelos elos que citam o UID.
- HPA e PDB: estado dos elos HPA e PDB que citam o UID; sem citacao, indeterminado.
- Service e Ingress: veredito de rota do appdiag (titulo da rota do netpath).
- EndpointSlice: passos Endpoints da rota do Service.
- Node: Ready do node; ausente de lista completa vira quebrado.
- ConfigMap, Secret, PVC: presente vira pronto (PVC pela fase); ausente de lista
  completa vira quebrado; fonte negada, nao servida, parcial ou desconhecida vira
  indeterminado com essa cobertura.

Pronto com cobertura diferente de completa vira indeterminado.

## Associacao

A aplicacao e associada por UID e namespace, e so quando o alvo tem UID e o
controlador lido tem o mesmo UID, tipo, nome e namespace. Sem isso, o workload vira
um no indeterminado com a identidade do alvo e nada e associado a ele; pod alvo sem
UID ou nao lido tambem vira no indeterminado. Depois: ReplicaSets pelo `OwnerUID` do
controlador, pods pelo `OwnerUID` do controlador ou de um ReplicaSet associado,
specs pelo UID do pod. Nome ou prefixo nunca associa um objeto a aplicacao.

As referencias que a propria API do Kubernetes faz por nome dentro do namespace
sao resolvidas assim, sempre no namespace do alvo: backend do Ingress, label
`kubernetes.io/service-name` da EndpointSlice, `spec.scaleTargetRef` do HPA,
`spec.nodeName` e os volumes e env do pod. O Service entra quando o seletor dele
seleciona um pod ja associado; o PDB, quando o seletor seleciona um pod associado
ou e indeterminado.

Linhas de rede de outros namespaces sao descartadas antes do netpath; nodes e
IngressClasses, que nao tem namespace, ficam. O grafo e a visao do namespace do
alvo: uma linha truncada ou negada em outro namespace nao muda nada nele, e nenhuma
evidencia de outro namespace vira certeza aqui.

Acima de `appdiag.MaxPods` pods associados, o diagnostico avalia so parte deles;
todos os pods ficam com cobertura parcial (nenhum fica pronto por ele) e o grafo fica
`Partial` e `Truncated`.

## Copias da mesma identidade

Identidade e o UID ou, sem UID, namespace e nome. Copias identicas contam uma vez.
Copias conflitantes viram um no com `Copies > 1`: o estado e o pior entre as copias,
a cobertura fica parcial, pronto vira indeterminado e o texto diz quantas copias ha.
As arestas sao a uniao das arestas de todas as copias, e toda aresta que toca um no
conflitante tem `Conflict` e nunca fica pronta. A spec do pod com copias conflitantes
marca o pod da mesma forma.

As linhas de rede do pod (`Network.Pods`) tambem sao copias. Cada combinacao de uma
copia do diagnostico com uma linha de rede do mesmo UID e uma versao do no, entao duas
linhas de rede divergentes (labels, Ready, terminando ou RV) deixam o pod conflitante.
A selecao por Service e a uniao: basta uma copia ter labels que o seletor aceita para a
aresta existir, e ela leva o pior estado de prontidao entre as copias. Ate 8 linhas de
rede por UID sao comparadas; acima disso, todas contam como copias, o pod e conflitante
e o grafo fica `Truncated`. Linha de rede truncada ou sem fatos de pod nao conta como
copia e nao justifica selecao.

## Arestas

| Tipo | De | Para | Origem da evidencia |
| --- | --- | --- | --- |
| roteia | Ingress | Service | `spec.rules[].backend` ou `spec.defaultBackend` |
| roteia | Service | EndpointSlice | `label kubernetes.io/service-name` |
| seleciona | Service, PDB | Pod | `spec.selector` |
| controla | Workload, ReplicaSet | ReplicaSet, Pod | `ownerReferences.uid` |
| agenda em | Pod | Node | `spec.nodeName` |
| monta | Pod | ConfigMap, Secret, PVC | volumes e env |
| escala | HPA | Workload | `spec.scaleTargetRef` |

O estado da aresta e o da relacao: rota do Ingress para aquele Service, prontidao do
pod selecionado, estado do node, do objeto montado e do HPA.

## Limites e layout

No maximo `MaxNodes` (200, ou menos por `Input.MaxNodes`) nos e 400 arestas. Os nos
sao mantidos por tipo (entrada, servico, workload, depois revisoes, pods, nodes e
configuracao) e, dentro do tipo, do mais grave para o mais saudavel. O excedente de
cada tipo vira um no de grupo ("mais N") com o pior estado e a pior cobertura dos
ocultos; sem espaco para um grupo por tipo, os ultimos tipos se juntam em um grupo
"Objetos". O grupo conta em `Conflicts` os nos conflitantes que absorve e, com
algum, nunca fica pronto. As arestas para nos ocultos passam para o grupo e, como
tocam um no conflitante, tem `Conflict` e nunca ficam prontas. Acima de 400 arestas, as
mais saudaveis saem primeiro. Qualquer corte marca `Truncated` e `Partial` e entra
nas lacunas, e toda lacuna marca `Partial`.

O layout e logico: coluna (Entrada, Servico, Workload, Revisoes, Pods, Nodes,
Configuracao) e linha. Cada coluna e ordenada pela menor linha dos vizinhos ja
posicionados, entao pods seguem o ReplicaSet dono e nodes e configuracao seguem os
pods; EndpointSlices ficam logo abaixo do Service delas; grupos vao ao fim.

## Fora deste pacote

- EndpointSlice para pod: a projecao do endpoint traz `targetRef` sem UID, entao a
  aresta nao e desenhada para nao associar por nome; o texto da slice diz isso.
- Jobs de CronJob e ControllerRevisions de StatefulSet nao sao nos, nem os pods dos
  Jobs.
- O adaptador (N2/D2) monta a entrada, isola sessao e garante uma observacao por
  identidade; o renderer (N3) desenha a partir das posicoes logicas.
