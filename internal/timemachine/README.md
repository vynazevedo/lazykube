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
| Node | condicao Ready, pressao de memoria, disco e PID, unschedulable, CPU e memoria de capacidade |
| Namespace | fase |

Os fatos sao enums, booleanos, inteiros e um fingerprint de 8 bytes: nenhum `Record` guarda
texto vindo do cluster. Valor fora do enum vira "valor desconhecido", distinto do `Unknown`
reportado pelo Kubernetes, e o texto original e descartado. O fingerprint de imagem e HMAC
com chave aleatoria por journal, que nunca sai do processo; serve apenas para dizer
"imagem mudou (valor omitido)". A projecao percorre no maximo 64 imagens e nunca copia o
objeto, entao a alocacao nao cresce com o tamanho da entrada.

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
`ObjectID` e o nome `namespace/nome` ficam so em memoria, fora dos registros; nome invalido
vira alias como `Pod#3`. A ordem e a `Seq` local de recebimento, nao a ordem do apiserver;
o resourceVersion nao e guardado nem comparado. Observacao com os mesmos fatos e omissoes
do registro anterior do objeto nao gera registro. Tombstone sem identidade completa gera
`OpGap`, nunca um delete inferido.

## Orcamento

O orcamento padrao e 64 MiB. O journal cobra um custo fixo por objeto (UID e nome no
maximo) e aloca registros em blocos de 256, cobrados inteiros antes de alocar. Se o
proximo custo passar do orcamento, a gravacao pausa: nada e apagado ou sobrescrito, o
registro entra em `Usage.Paused` com horario e `Dropped` conta o que foi descartado dali em
diante. `Used` nunca passa de `Budget`.

## Demo e lista de mudancas

`Journal.Changes(n)` devolve as ultimas mudancas, da mais nova para a mais antiga, com o
diff apenas dos campos do tipo. `NewDemo` monta um journal sintetico com horarios fixos:
escala, troca de imagem, restarts, pressao de no, delete e recriacao com o mesmo nome,
fase fora do enum, tombstone sem identidade e uma Secret recusada. `ui.RecentChanges`
desenha essa lista; ela ainda nao esta ligada a nenhuma tela.

## Limites

Projecao reduz exposicao mas nao prova ausencia de segredo em campo permitido: numeros e
contagens ainda revelam a operacao do cluster. O nome em memoria pode ser sensivel. Nada
aqui grava em disco, assina informers, calcula topologia ou faz replay; habilitar com
dados reais depende das fases seguintes e da decisao de risco da spec.
