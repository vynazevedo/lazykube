# Montagem do grafo de acesso (netgraph)

Pacote puro que monta o `netpath.Graph` de um alvo a partir de assinaturas de
recursos ja abertas e chama `netpath.AccessContext`. Foi extraido de
`internal/app/access.go` sem mudanca de comportamento, para que a TUI e o
adaptador do desktop usem a mesma montagem. Nao importa Bubble Tea, client-go nem
rede: so `data`, `netpath` e o tipo de GVR.

## O que faz

- `Leaves(Target)` diz quais recursos assinar para o alvo:
  - sempre Services, EndpointSlices, Ingresses e Pods no namespace do alvo, e IngressClasses no cluster;
  - Nodes, exceto para Ingress;
  - NetworkPolicies para Pod e workload;
  - para workload, o proprio recurso filtrado pelo nome.
- `Source.Read` le uma assinatura em paginas de 500 ate 5000 linhas. Se o cursor
  some no meio da leitura, tenta de novo, ate 3 vezes; sem leitura consistente, o
  conjunto fica desconhecido.
- `Unsubscribed` traduz o catalogo quando nao ha assinatura: ausente vira
  `SetAbsent`, negado vira `SetDenied`, o resto fica desconhecido.
- `Request.Run` monta o grafo, encontra a linha do alvo por namespace, nome e UID e
  marca o alvo como sumido quando ha outro UID com o mesmo nome ou quando a lista
  propria e conhecida e nao o contem. As labels do template so entram quando os
  fatos de rede da linha nao foram truncados. Fontes em leitura pontual ganham uma
  nota no relatorio.

## Cobertura

O conjunto so e `SetKnown` com cobertura completa ou de leitura pontual, sem
truncamento e sem cursor pendente. Negado vira `SetDenied`. Coleta em andamento
marca a visao como carregando. Qualquer outro estado fica `SetUnknown`.

## Cancelamento

`Read` e `Run` observam o contexto antes de cada pagina e antes de cada fonte.
Cancelado, `Run` devolve o erro do contexto e uma visao vazia.
