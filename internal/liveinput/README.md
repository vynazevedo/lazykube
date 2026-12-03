# Entrada real do diagnostico (liveinput)

Pacote puro do adaptador de dados reais do desktop. Por enquanto so traduz a
cobertura de uma fonte observada pela sessao (`data.Coverage` mais o que a
leitura sabe sobre corte, cursor, catalogo e geracao) para a cobertura do
diagnostico (`appdiag.Coverage`) e o estado de conjunto do caminho de rede
(`netpath.SetState`). Nao importa client-go, Bubble Tea, Wails, `guard` nem `app`.

## Regra

`Classify(obs, geracao, agora)` devolve cobertura, estado de conjunto e motivo.
So uma lista inteira e recente e completa:

| Observacao | appdiag | netpath | Motivo |
| --- | --- | --- | --- |
| desligada por politica | Disabled | SetUnknown | nao lido por politica |
| desligada nesta versao | Disabled | SetUnknown | fonte nao lida nesta versao |
| de outra geracao da sessao | Stale | SetUnknown | leitura de outra geracao |
| corte por trabalho, `Truncated` ou cursor, com ListOnly vencida, sem horario, no futuro ou sem relogio monotonico | Stale | SetUnknown | o motivo do prazo |
| corte por trabalho, `Truncated` ou cursor, com lista (completa, ListOnly dentro do prazo ou parcial) | Partial | SetUnknown | o motivo do corte |
| corte em qualquer outro estado, assinada ou nao | Unknown | SetUnknown | o motivo do corte |
| sem assinatura, catalogo ausente | NotServed | SetAbsent | recurso ausente no catalogo |
| sem assinatura, catalogo negado | Denied | SetDenied | recurso negado no catalogo |
| sem assinatura, outro catalogo | Unknown | SetUnknown | fonte nao assinada |
| completa | Complete | SetKnown | nenhum |
| ListOnly ha menos de 60 s | Complete | SetKnown | nenhum |
| ListOnly vencida, sem horario ou no futuro | Stale | SetUnknown | leitura pontual vencida |
| ListOnly com horario sem relogio monotonico | Stale | SetUnknown | horario sem relogio monotonico |
| parcial | Partial | SetUnknown | lista parcial |
| sem permissao | Denied | SetDenied | sem permissao |
| nao suportada (discovery sem list nem watch) | NotServed | SetUnknown | lista nao oferecida pelo cluster |
| indisponivel (sessao fechada, assinatura cancelada, cliente indisponivel) | Unknown | SetUnknown | fonte indisponivel neste app |
| coletando | Collecting | SetUnknown | coletando |
| obsoleta | Stale | SetUnknown | desatualizada |
| desligada na origem | Disabled | SetUnknown | fonte desligada na origem |
| qualquer outro estado | Unknown | SetUnknown | estado desconhecido |

- A ordem dos testes e a da tabela: desligada vence geracao, que vence o prazo da
  ListOnly, que vence o corte, que vence assinatura e estado. Toda condicao que
  torna a leitura nao atual vence as que a tornam parcial: corte nunca devolve
  atualidade a uma leitura vencida. O corte vale para todos os estados e catalogos:
  depois dele nada e completo, ausente, negado ou nao servido.
- Ausencia (`SetAbsent`) so sai da prova propria do catalogo, sem assinatura e sem
  corte. Nao servido so sai do catalogo ausente ou de discovery sem verbo de leitura.
  Negado so sai do catalogo negado ou do 403 da propria lista. Indisponivel e um
  fato do nosso lado (sessao, assinatura ou cliente), nunca do cluster, e o texto
  cru do motivo nunca decide nada.
- O TTL de ListOnly (`ListOnlyTTL`, 60 s) conta pelo relogio monotonico de
  `time.Time`: horario sem leitura monotonica (vindo de serializacao ou de
  `Round(0)`) nunca e recente. A troca de geracao invalida a leitura mesmo dentro do
  prazo.
- Sem corte e fora do ListOnly, o estado de conjunto coincide com o que a TUI
  calcula em `netgraph.Source.Read` e `netgraph.Unsubscribed`. Com corte o desktop e
  mais estrito: o conjunto fica desconhecido mesmo onde a TUI mostra negado. O teste
  `TestAgreesWithTheTerminalOutsideListOnly` confere as duas coisas sobre o enum.

## Conjunto de rede

`Verdict.NetworkSet(rows)` monta o `netpath.Set` com `Current` igual a
`appdiag.Current(Coverage)` e so guarda as linhas quando o conjunto tem leitura
atual: conhecido, ou desconhecido vindo de leitura parcial ou coletando. Negado,
ausente, desligado, desatualizado, indisponivel e nao servido chegam sem linhas,
entao nenhum fato retido vira causa nem ligacao na topologia.
