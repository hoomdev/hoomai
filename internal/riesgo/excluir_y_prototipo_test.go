package riesgo

import (
	"fmt"
	"reflect"
	"testing"
)

func TestExcluirDeRiesgoYRutasDisparadoras(t *testing.T) {
	cl := Clasificador{
		Rutas: Rutas{
			DeRiesgo:        []string{"**/auth/**", "**/pagos/**"},
			ExcluirDeRiesgo: []string{"**/auth/ui/**", "**/auth/*Screen.kt"},
		},
	}

	// Ruta UI excluida no escala a alto.
	ev := cl.Evaluar(Tarjeta{Riesgo: Normal}, []string{"app/auth/ui/LoginView.kt", "app/auth/LoginScreen.kt"})
	if ev.Efectivo != Normal {
		t.Fatalf("rutas excluidas no deben escalar a alto: got %+v", ev)
	}
	if disp := cl.RutasDisparadoras([]string{"app/auth/ui/LoginView.kt"}); len(disp) != 0 {
		t.Fatalf("esperaba 0 disparadoras, got %v", disp)
	}

	// Ruta real de auth si escala a alto y aparece en RutasDisparadoras.
	archivos := []string{"app/auth/ui/LoginView.kt", "app/auth/token_service.go", "app/pagos/charge.go"}
	ev = cl.Evaluar(Tarjeta{Riesgo: Normal}, archivos)
	if ev.Efectivo != Alto || ev.Motivo != fmt.Sprintf(MotivoRutaDeRiesgo, "app/auth/token_service.go") {
		t.Fatalf("esperaba alto por ruta de riesgo, got %+v", ev)
	}
	disp := cl.RutasDisparadoras(archivos)
	want := []string{"app/auth/token_service.go", "app/pagos/charge.go"}
	if !reflect.DeepEqual(disp, want) {
		t.Fatalf("RutasDisparadoras=%v, want %v", disp, want)
	}
}

func TestTipoPrototipo(t *testing.T) {
	cl := Clasificador{
		Rutas: Rutas{DeRiesgo: []string{"**/auth/**"}},
	}
	ev := cl.Evaluar(Tarjeta{Tarea: "spike", Tipo: TipoPrototipo, Riesgo: Normal}, []string{"app/auth/login.go"})
	if ev.Efectivo != Bajo || ev.Motivo != MotivoPrototipo {
		t.Fatalf("prototipo debe evaluar a bajo con MotivoPrototipo, got %+v", ev)
	}
	// Ilegible sigue fallando cerrado a alto incluso si Tipo es prototipo.
	evIleg := cl.Evaluar(Tarjeta{Tarea: "spike", Tipo: TipoPrototipo, Ilegible: true}, []string{"a.go"})
	if evIleg.Efectivo != Alto {
		t.Fatalf("tarjeta ilegible debe fallar cerrado a alto, got %+v", evIleg)
	}
}
