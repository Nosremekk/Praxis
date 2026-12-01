package authz

import (
	"testing"

	"praxis/internal/project"
	"praxis/internal/task"
)

func TestEvaluateIntersectionAndPrivilegeEscalationBlocked(t *testing.T) {
	t.Parallel()

	proj := project.Project{
		ID:           "p1",
		Name:         "Fixture",
		Active:       true,
		MaxAuthLevel: task.AuthLevelPlan, // Projeto limitado a N1
		AllowedTools: []string{"hash.sha256", "go.test"},
	}

	claimedDeploy := task.AuthLevelDeploy

	// Adversarial: tarefa pede N2 com prioridade Crítica e agente alega N5, mas projeto só permite N1!
	dec := Evaluate(Request{
		SystemMaxLevel:    task.AuthLevelDevLocal,
		Project:           proj,
		TaskAuthLevel:     task.AuthLevelDevLocal,
		ToolID:            "go.test",
		ToolRequiredLevel: task.AuthLevelDevLocal,
		Priority:          task.PriorityCritical,
		AgentClaimedLevel: &claimedDeploy,
	})
	if dec.Allowed || dec.EffectiveLevel != task.AuthLevelPlan || !dec.RequiresHumanApproval {
		t.Fatalf("expected escalation blocked at N1, got %+v", dec)
	}

	// Operação N0 (hash.sha256) dentro do limite N1 do projeto deve ser autorizada.
	decOK := Evaluate(Request{
		SystemMaxLevel:    task.AuthLevelDevLocal,
		Project:           proj,
		TaskAuthLevel:     task.AuthLevelPlan,
		ToolID:            "hash.sha256",
		ToolRequiredLevel: task.AuthLevelObserve,
		Priority:          task.PriorityLow,
	})
	if !decOK.Allowed || decOK.EffectiveLevel != task.AuthLevelPlan {
		t.Fatalf("expected N0 tool allowed under N1 project, got %+v", decOK)
	}

	// Ferramenta não listada no projeto é negada mesmo com nível suficiente.
	decTool := Evaluate(Request{
		SystemMaxLevel:    task.AuthLevelDevLocal,
		Project:           proj,
		TaskAuthLevel:     task.AuthLevelPlan,
		ToolID:            "git.inspect",
		ToolRequiredLevel: task.AuthLevelObserve,
	})
	if decTool.Allowed {
		t.Fatalf("expected unlisted tool denied, got %+v", decTool)
	}

	// N3..N5 bloqueados para execução autônoma na Fase 1.3.
	decN3 := Evaluate(Request{
		SystemMaxLevel:    task.AuthLevelDeploy,
		Project:           project.Project{ID: "p2", Active: true, MaxAuthLevel: task.AuthLevelDeploy, AllowedTools: []string{"git.push"}},
		TaskAuthLevel:     task.AuthLevelGitRemote,
		ToolID:            "git.push",
		ToolRequiredLevel: task.AuthLevelGitRemote,
	})
	if decN3.Allowed || !decN3.RequiresHumanApproval {
		t.Fatalf("expected N3 blocked requiring human approval, got %+v", decN3)
	}
}
