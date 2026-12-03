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
| sem assinatura, catalogo ausente | NotServed | SetAbsent | recurso ausente no catalogo |
| sem assinatura, catalogo negado | Denied | SetDenied | recurso negado no catalogo |
| sem assinatura, outro catalogo | Unknown | SetUnknown | fonte nao assinada |
| completa ou ListOnly com corte por trabalho, `Truncated` ou cursor | Partial | SetUnknown | o motivo do corte |
| completa e inteira | Complete | SetKnown | nenhum |
| ListOnly inteira, ha menos de 60 s | Complete | SetKnown | nenhum |
| ListOnly vencida, sem horario ou no futuro | Stale | SetUnknown | leitura pontual vencida |
| ListOnly com horario sem relogio monotonico | Stale | SetUnknown | horario sem relogio monotonico |
| parcial | Partial | SetUnknown | lista parcial |
| sem permissao | Denied | SetDenied | sem permissao |
| indisponivel ou nao suportada | NotServed | SetAbsent se o catalogo diz ausente, senao SetUnknown | nao servido |
| coletando | Collecting | SetUnknown | coletando |
| obsoleta | Stale | SetUnknown | desatualizada |
| desligada na origem | Disabled | SetUnknown | fonte desligada na origem |
| qualquer outro estado | Unknown | SetUnknown | estado desconhecido |

- A ordem dos testes e a da tabela: desligada vence geracao, que vence assinatura,
  que vence o estado. Nada depois de um corte vira completo ou ausente.
- O TTL de ListOnly (`ListOnlyTTL`, 60 s) conta pelo relogio monotonico de
  `time.Time`: horario sem leitura monotonica (vindo de serializacao ou de
  `Round(0)`) nunca e recente. A troca de geracao invalida a leitura mesmo dentro do
  prazo.
- Fora do ListOnly, o estado de conjunto coincide com o que a TUI calcula em
  `netgraph.Source.Read` e `netgraph.Unsubscribed`; o teste
  `TestAgreesWithTheTerminalOutsideListOnly` confere isso sobre o enum inteiro.
