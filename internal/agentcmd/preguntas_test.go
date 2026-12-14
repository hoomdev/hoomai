package agentcmd

import (
	"bytes"
	"testing"

	"github.com/hoomdev/hoomai/internal/envelope"
	"github.com/hoomdev/hoomai/internal/taskcmd"
)

func TestArquitectoPausaConPreguntasValidas(t *testing.T) {
	root := repo(t)
	if err := taskcmd.Start(root, "app-15", "main"); err != nil {
		t.Fatal(err)
	}
	script := `mkdir -p .hoom/specs
cat > .hoom/specs/app-15.preguntas.yaml <<'EOF'
ronda: 1
resumen: Decisiones de UX para reacciones y comentarios
preguntas:
  - id: P-1
    texto: Donde van los comentarios?
    opciones:
      - Al final del recuerdo
      - En un sheet modal
    recomendada: Al final del recuerdo
EOF
`
	fakeProvider(t, "claude", script)
	var out bytes.Buffer
	res, err := Run(root, "main", Options{
		Role:     "arquitecto",
		Provider: "claude",
		Task:     "app-15",
		Prompt:   "Prepara el spec de app-15 o deja preguntas si falta definir UX.",
	}, &out)
	if err != nil {
		t.Fatalf("Run error: %v\n%s", err, out.String())
	}
	if res.Status != envelope.StatusWaitingAnswers || res.Stage != "preguntas" || res.ExitCode != 0 {
		t.Fatalf("esperaba esperando-respuestas/preguntas/0, dio status=%q stage=%q exit=%d\n%s",
			res.Status, res.Stage, res.ExitCode, out.String())
	}
	if res.VerdictID != "" {
		t.Fatalf("no debe emitir veredicto al pausar por preguntas: %q", res.VerdictID)
	}
	if abVeredictos(t, root) != 0 {
		t.Fatalf("no debe crear veredictos en disco")
	}
}

func TestArquitectoPreguntasInvalidasCierraEnScope(t *testing.T) {
	root := repo(t)
	if err := taskcmd.Start(root, "app-16", "main"); err != nil {
		t.Fatal(err)
	}
	script := `mkdir -p .hoom/specs
cat > .hoom/specs/app-16.preguntas.yaml <<'EOF'
ronda: 2
preguntas:
  - id: P-1
    texto: Esto viola MaxRonda
EOF
`
	fakeProvider(t, "claude", script)
	var out bytes.Buffer
	res, err := Run(root, "main", Options{
		Role:     "arquitecto",
		Provider: "claude",
		Task:     "app-16",
		Prompt:   "Prepara el spec de app-16.",
	}, &out)
	if err != nil {
		t.Fatalf("Run error: %v\n%s", err, out.String())
	}
	if res.Stage != "scope" || res.ExitCode != 1 {
		t.Fatalf("preguntas invalidas deben cerrar en scope con exit 1: stage=%q status=%q exit=%d",
			res.Stage, res.Status, res.ExitCode)
	}
}
