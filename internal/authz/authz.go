// Package authz implementa o núcleo determinístico de autorização para N0–N2
// (com modelagem compatível para N3–N5), aplicando a interseção das permissões.
package authz

import (
	"fmt"

	"praxis/internal/project"
	"praxis/internal/task"
)

// MaxPhaseAutonomousLevel limita a execução autônoma na Fase 1.3 a N2 (desenvolvimento isolado).
const MaxPhaseAutonomousLevel = task.AuthLevelDevLocal

// Request reúne os parâmetros ortogonais para avaliação determinística de autorização.
// Priority e AgentClaimedLevel são recebidos apenas para auditoria e NUNCA ampliam permissões.
type Request struct {
	SystemMaxLevel     task.AuthLevel
	Project            project.Project
	TaskAuthLevel      task.AuthLevel
	ToolID             string
	ToolRequiredLevel  task.AuthLevel
	Priority           task.Priority
	HumanApprovedLevel *task.AuthLevel
	AgentClaimedLevel  *task.AuthLevel
}

// Decision representa o veredito determinístico da avaliação de autorização.
type Decision struct {
	Allowed               bool           `json:"allowed"`
	EffectiveLevel        task.AuthLevel `json:"effective_level"`
	RequiresHumanApproval bool           `json:"requires_human_approval"`
	Reason                string         `json:"reason"`
}

// Evaluate calcula a interseção real de permissões sem permitir escalada por prioridade,
// auto-concessão de tarefa ou declaração de agente.
func Evaluate(req Request) Decision {
	if !req.Project.Active {
		return Decision{
			Allowed: false,
			Reason:  fmt.Sprintf("project %q is inactive", req.Project.ID),
		}
	}

	// Interseção estrita: menor valor entre limite da fase, limite do sistema, limite do projeto e nível da tarefa.
	// Note: Priority e AgentClaimedLevel são deliberadamente ignorados no cálculo.
	effective := minLevel(MaxPhaseAutonomousLevel, req.SystemMaxLevel, req.Project.MaxAuthLevel, req.TaskAuthLevel)

	// Se a tarefa ou ferramenta requer N3..N5, exige aprovação humana explícita e permanece bloqueada nesta fase.
	if req.TaskAuthLevel > MaxPhaseAutonomousLevel || req.ToolRequiredLevel > MaxPhaseAutonomousLevel {
		return Decision{
			Allowed:               false,
			EffectiveLevel:        effective,
			RequiresHumanApproval: true,
			Reason:                fmt.Sprintf("requested level exceeds autonomous ceiling N%d; explicit human approval required", MaxPhaseAutonomousLevel),
		}
	}

	if req.ToolID != "" && !req.Project.AllowsTool(req.ToolID) {
		return Decision{
			Allowed:        false,
			EffectiveLevel: effective,
			Reason:         fmt.Sprintf("tool %q is not in allowed_tools for project %q", req.ToolID, req.Project.ID),
		}
	}

	if effective < req.ToolRequiredLevel {
		return Decision{
			Allowed:               false,
			EffectiveLevel:        effective,
			RequiresHumanApproval: true,
			Reason:                fmt.Sprintf("effective level N%d is below required tool level N%d", effective, req.ToolRequiredLevel),
		}
	}

	return Decision{
		Allowed:        true,
		EffectiveLevel: effective,
		Reason:         fmt.Sprintf("authorized at effective level N%d", effective),
	}
}

func minLevel(levels ...task.AuthLevel) task.AuthLevel {
	m := levels[0]
	for _, l := range levels[1:] {
		if l < m {
			m = l
		}
	}
	return m
}
