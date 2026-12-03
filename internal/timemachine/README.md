# timemachine

Journal local das mudancas observadas, primeira parte (T1) da maquina do tempo descrita em
`.local/docs/specs/maquina-do-tempo.md`. Pacote puro: sem disco, sem rede, sem goroutines e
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

A identidade e o UID: cada UID recebe um `ObjectID` aleatorio de 16 bytes. Mesmo nome com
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

## Orcamento

O orcamento padrao e 64 MiB e e um orcamento logico interno do journal. Ele cobra uma
reserva fixa de leitura desde a criacao (uma pagina de `Changes` no pior caso), um custo
fixo por objeto (UID e nome no tamanho maximo e folga de mapa) e blocos de 256 registros,
cobrados inteiros antes de alocar. Se o proximo custo passar do orcamento, a gravacao
pausa: nada e apagado ou sobrescrito, `Usage.Paused` guarda o horario e `Dropped` conta o
que foi descartado dali em diante. `Used` nunca passa de `Budget`, e um teste mede o heap
real com UID e nome no tamanho maximo ate a pausa e confirma que ele fica abaixo do
orcamento.

Leituras sao paginadas: `Records(from, limit)` e `Changes(limit)` devolvem no maximo 64
itens, copiados sob o mutex, uma leitura por vez. A copia entregue pertence ao chamador e
nao e cobrada: quem guardar varias paginas responde por elas. Por isso este orcamento nao
e o limite global de 64 MiB da spec (fila, indices e replay): a integracao com dados reais
(T2) fica bloqueada ate existir esse limite global medido (T7).

## Demo e lista de mudancas

`Journal.Changes(n)` devolve as ultimas mudancas, da mais nova para a mais antiga, com o
diff apenas dos campos do tipo. A mudanca e decidida pelos valores exatos, nunca pelo texto
formatado, e os formatos nao perdem informacao: memoria na maior unidade binaria que divide o
valor (`8193Mi`, `8Gi`, ou bytes), CPU em cores ou millicores, contagens inteiras, e
"sem valor" so para o -1 de ausencia. Um byte ou um millicore de diferenca aparece. `NewDemo` monta um journal sintetico com horarios fixos:
escala, troca de imagem, restarts, pressao de no, delete e recriacao com o mesmo nome,
fase fora do enum, tombstone sem identidade e uma Secret recusada. `ui.RecentChanges`
desenha essa lista; ela ainda nao esta ligada a nenhuma tela.

## Limites

Projecao reduz exposicao mas nao prova ausencia de segredo em campo permitido: numeros,
contagens e capacidades ainda revelam a operacao do cluster, e o nome em memoria pode ser
sensivel. Em 2026-12-02 o usuario decidiu permitir esses metadados, inclusive nomes e
imagens, nunca Secret; a decisao nao amplia a allowlist acima. Nada aqui grava em disco,
assina informers, calcula topologia ou faz replay; disco privado com ACL por plataforma,
retencao de 24h e apagar ou desligar continuam nas fases seguintes.
