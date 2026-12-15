package dominio

import (
	"net/mail"
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	reUbigeo      = regexp.MustCompile(`^[0-9]{6}$`)
	reCodigoSunat = regexp.MustCompile(`^[0-9]{4}$`)
)

// requerido valida un texto obligatorio (ya recortado) de hasta max runas.
func requerido(errs Errores, campo, v string, maxRunas int) {
	switch {
	case v == "":
		errs.Agregar(campo, "Es obligatorio.")
	case utf8.RuneCountInString(v) > maxRunas:
		errs.Agregar(campo, "Supera el máximo de caracteres.")
	}
}

// opcional valida un texto opcional (nil o recortado no vacío).
func opcional(errs Errores, campo string, v *string, maxRunas int) {
	if v != nil && utf8.RuneCountInString(*v) > maxRunas {
		errs.Agregar(campo, "Supera el máximo de caracteres.")
	}
}

func ubigeoValido(errs Errores, campo, v string) {
	if !reUbigeo.MatchString(v) {
		errs.Agregar(campo, "Debe ser un código de distrito INEI de 6 dígitos.")
	}
}

// emailValido: una dirección simple (sin nombre ni <>), como format: email.
func emailValido(v string) bool {
	a, err := mail.ParseAddress(v)
	return err == nil && a.Address == v && a.Name == ""
}

// Recortar quita espacios a los extremos.
func Recortar(s string) string { return strings.TrimSpace(s) }

// RecortarOpcional recorta y convierte "" en nil.
func RecortarOpcional(s *string) *string {
	if s == nil {
		return nil
	}
	v := strings.TrimSpace(*s)
	if v == "" {
		return nil
	}
	return &v
}
