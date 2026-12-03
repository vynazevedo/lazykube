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
  referenciados. Ate 64 nomes de cada tipo por pod.
- `ConfigMaps`, `Secrets`, `Claims`: somente metadados (namespace, nome, UID,
  resourceVersion e, no PVC, a fase). Secret nunca tem conteudo no DTO.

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

A aplicacao e associada por UID e namespace: ReplicaSets pelo `OwnerUID` do
controlador, pods pelo `OwnerUID` do controlador ou de um ReplicaSet associado,
specs pelo UID do pod. Nome ou prefixo nunca associa um objeto a aplicacao.

As referencias que a propria API do Kubernetes faz por nome dentro do namespace
sao resolvidas assim, sempre no namespace do alvo: backend do Ingress, label
`kubernetes.io/service-name` da EndpointSlice, `spec.scaleTargetRef` do HPA,
`spec.nodeName` e os volumes e env do pod. O Service entra quando o seletor dele
seleciona um pod ja associado; o PDB, quando o seletor seleciona um pod associado
ou e indeterminado.

Linhas de rede de outros namespaces sao descartadas antes do netpath; nodes e
IngressClasses, que nao tem namespace, ficam.

## Copias da mesma identidade

Identidade e o UID ou, sem UID, namespace e nome. Copias identicas contam uma vez.
Copias conflitantes viram um no com `Copies > 1`: o estado e o pior entre as copias,
a cobertura fica parcial, pronto vira indeterminado e o texto diz quantas copias ha.
As arestas sao a uniao das arestas de todas as copias, e toda aresta que toca um no
conflitante tem `Conflict` e nunca fica pronta. A spec do pod com copias conflitantes
marca o pod da mesma forma.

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
"Objetos". As arestas para nos ocultos passam para o grupo. Acima de 400 arestas, as
mais saudaveis saem primeiro. Qualquer corte marca `Truncated` e `Partial` e entra
nas lacunas.

O layout e logico: coluna (Entrada, Servico, Workload, Revisoes, Pods, Nodes,
Configuracao) e linha. Cada coluna e ordenada pela menor linha dos vizinhos ja
posicionados, entao pods seguem o ReplicaSet dono e nodes e configuracao seguem os
pods; EndpointSlices ficam logo abaixo do Service delas; grupos vao ao fim.

## Fora deste pacote

- EndpointSlice para pod: a projecao do endpoint traz `targetRef` sem UID, entao a
  aresta nao e desenhada para nao associar por nome.
- Jobs de CronJob e ControllerRevisions de StatefulSet nao sao nos.
- O adaptador (N2/D2) monta a entrada, isola sessao e garante uma observacao por
  identidade; o renderer (N3) desenha a partir das posicoes logicas.
