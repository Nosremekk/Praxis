package validator

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// ValidationProfile identifica explicitamente o perfil de linguagem da validação independente.
// Go permanece como perfil padrão; novos perfis (ex.: Java, C, JavaScript) podem ser
// adicionados futuramente neste ponto sem criar sistema de plugins ou DSL.
type ValidationProfile string

const (
	ProfileGo            ValidationProfile = "go"
	ProfilePython        ValidationProfile = "python"
	ProfileDocumentation ValidationProfile = "documentation"
)

// PythonTestFramework especifica explicitamente o framework de testes Python autorizado.
type PythonTestFramework string

const (
	PythonFrameworkAuto     PythonTestFramework = ""
	PythonFrameworkUnittest PythonTestFramework = "unittest"
	PythonFrameworkPytest   PythonTestFramework = "pytest"
)

var (
	// ErrUnsupportedProfile indica que o perfil de validação solicitado não é suportado.
	ErrUnsupportedProfile = errors.New("unsupported validation profile")

	// ErrPythonEnvIncompatible indica que o interpretador, virtualenv ou framework Python
	// exigido não está disponível ou não é compatível com o isolamento Bubblewrap.
	ErrPythonEnvIncompatible = errors.New("python validation environment unavailable or incompatible")
)

// NormalizeProfile valida e normaliza o perfil solicitado, preservando ProfileGo como padrão.
func NormalizeProfile(p ValidationProfile) (ValidationProfile, error) {
	switch ValidationProfile(strings.ToLower(strings.TrimSpace(string(p)))) {
	case "", ProfileGo:
		return ProfileGo, nil
	case ProfilePython:
		return ProfilePython, nil
	case ProfileDocumentation:
		return ProfileDocumentation, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrUnsupportedProfile, p)
	}
}

// InspectTestsForProfile despacha a inspeção estrutural de testes conforme o perfil.
func InspectTestsForProfile(ctx context.Context, profile ValidationProfile, rootDir, pythonBin string) ([]TestSymbol, []PythonSyntaxError, error) {
	p, err := NormalizeProfile(profile)
	if err != nil {
		return nil, nil, err
	}
	switch p {
	case ProfileGo:
		syms, err := InspectGoTestsAST(rootDir)
		return syms, nil, err
	case ProfilePython:
		res, err := InspectPythonAST(ctx, pythonBin, rootDir)
		if err != nil {
			return nil, nil, err
		}
		return res.ToTestSymbols(), res.SyntaxErrors, nil
	case ProfileDocumentation:
		// Perfil documental não compila nem executa testes de código do projeto alvo.
		return nil, nil, nil
	default:
		return nil, nil, fmt.Errorf("%w: %q", ErrUnsupportedProfile, p)
	}
}
