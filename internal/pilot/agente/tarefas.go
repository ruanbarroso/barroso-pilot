package agente

import "github.com/ruanbarroso/barroso-pilot/internal/pilot/tarefas"

// atualizarTarefa cria ou renomeia a tarefa em curso. O título nasce na
// primeira ação do pedido (ou antes, pelo Pilot), e pode ser refinado depois.
func (a *Agente) atualizarTarefa(titulo string) {
	if a.c.Tarefas == nil {
		return
	}
	a.mu.Lock()
	id := a.tarefaID
	a.mu.Unlock()
	if id == "" {
		t, err := a.c.Tarefas.Nova(titulo)
		if err != nil {
			a.logf("não consegui guardar tarefa: %v", err)
			return
		}
		a.mu.Lock()
		a.tarefaID = t.ID
		a.mu.Unlock()
		return
	}
	if err := a.c.Tarefas.Atualizar(id, func(t *tarefas.Tarefa) { t.Titulo = titulo }); err != nil {
		a.logf("não consegui atualizar título da tarefa: %v", err)
	}
}

// anotarTarefa guarda um passo já executado, sem depender do modelo lembrar de
// chamar uma ferramenta de anotação. O pacote limita a quantidade e o tamanho.
func (a *Agente) anotarTarefa(texto string) {
	if a.c.Tarefas == nil {
		return
	}
	a.mu.Lock()
	id := a.tarefaID
	a.mu.Unlock()
	if id != "" {
		if err := a.c.Tarefas.Nota(id, texto); err != nil {
			a.logf("não consegui anotar tarefa: %v", err)
		}
	}
}

// pausarTarefa marca a tarefa atual como pausada, se houver.
func (a *Agente) pausarTarefa() {
	a.marcarTarefa(tarefas.Pausada, "")
}

// encerrarTarefa marca como concluída ou falha, com o resumo do modelo.
func (a *Agente) encerrarTarefa(resumo string, falhou bool) {
	estado := tarefas.Concluida
	if falhou {
		estado = tarefas.Falhou
	}
	a.marcarTarefa(estado, resumo)
}

func (a *Agente) marcarTarefa(estado tarefas.Estado, resumo string) {
	if a.c.Tarefas == nil {
		return
	}
	a.mu.Lock()
	id := a.tarefaID
	a.tarefaID = ""
	a.mu.Unlock()
	if id == "" {
		return
	}
	if err := a.c.Tarefas.Atualizar(id, func(t *tarefas.Tarefa) { t.Estado, t.Resumo = estado, resumo }); err != nil {
		a.logf("não consegui marcar tarefa %s: %v", estado, err)
	}
}
