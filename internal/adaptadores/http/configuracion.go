package httpapi

import (
	"net/http"
	"time"

	"github.com/sygns13/sisventas-v2-organizacion/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-organizacion/internal/dominio"
)

const msgFecha = "Debe ser una fecha con formato AAAA-MM-DD."

// fecha lee una fecha AAAA-MM-DD; agrega el error al campo si no lo es.
func fecha(errs dominio.Errores, campo, v string) time.Time {
	f, err := dominio.ParseFecha(v)
	if err != nil {
		errs.Agregar(campo, msgFecha)
	}
	return f
}

// tasaJSON = TasaImpuestoDatos del contrato. El porcentaje es texto
// ("18.00", ADR-013): un número JSON → 422 de tipo.
type tasaJSON struct {
	CodigoTributo  *string `json:"codigoTributo"`
	Nombre         *string `json:"nombre"`
	Porcentaje     *string `json:"porcentaje"`
	VigenteDesde   *string `json:"vigenteDesde"`
	VigenteHasta   *string `json:"vigenteHasta"`
	Predeterminada *bool   `json:"predeterminada"`
}

func (j tasaJSON) dominio() (dominio.DatosTasa, error) {
	errs := dominio.Errores{}
	obligatorios(errs, map[string]bool{
		"codigoTributo": j.CodigoTributo == nil, "nombre": j.Nombre == nil, "porcentaje": j.Porcentaje == nil,
		"vigenteDesde": j.VigenteDesde == nil, "predeterminada": j.Predeterminada == nil,
	})
	if err := errs.Err(); err != nil {
		return dominio.DatosTasa{}, err
	}
	d := dominio.DatosTasa{
		CodigoTributo: *j.CodigoTributo, Nombre: *j.Nombre, Porcentaje: *j.Porcentaje,
		VigenteDesde: fecha(errs, "vigenteDesde", *j.VigenteDesde), Predeterminada: *j.Predeterminada,
	}
	if j.VigenteHasta != nil {
		d.VigenteHasta = new(fecha(errs, "vigenteHasta", *j.VigenteHasta))
	}
	return d, errs.Err()
}

func leerTasa(w http.ResponseWriter, r *http.Request) (dominio.DatosTasa, error) {
	var j tasaJSON
	if err := leerJSON(w, r, &j); err != nil {
		return dominio.DatosTasa{}, err
	}
	return j.dominio()
}

// POST /tasas-impuesto (H-ORG-04), con Idempotency-Key.
func (h handlers) registrarTasa(w http.ResponseWriter, r *http.Request) {
	d, err := leerTasa(w, r)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	t, err := h.org.RegistrarTasa(r.Context(), actor(r), d)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	w.Header().Set("Location", Prefijo+"/tasas-impuesto/"+t.ID.String())
	escribirJSON(w, r, http.StatusCreated, t.Version, aplicacion.VistaTasa(t))
}

// PUT /tasas-impuesto/{id}: solo una tasa aún no vigente (ORG-R4).
func (h handlers) modificarTasa(w http.ResponseWriter, r *http.Request) {
	id, err := idRecurso(r)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	version, err := leerIfMatch(r)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	d, err := leerTasa(w, r)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	t, err := h.org.ModificarTasa(r.Context(), actor(r), id, version, d)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	escribirJSON(w, r, http.StatusOK, t.Version, aplicacion.VistaTasa(t))
}

// cierreJSON = CierreVigencia del contrato.
type cierreJSON struct {
	VigenteHasta *string `json:"vigenteHasta"`
}

// POST /tasas-impuesto/{id}/cerrar-vigencia.
func (h handlers) cerrarVigencia(w http.ResponseWriter, r *http.Request) {
	id, err := idRecurso(r)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	version, err := leerIfMatch(r)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	var j cierreJSON
	if err := leerJSON(w, r, &j); err != nil {
		escribirError(w, r, err)
		return
	}
	errs := dominio.Errores{}
	obligatorios(errs, map[string]bool{"vigenteHasta": j.VigenteHasta == nil})
	var hasta time.Time
	if j.VigenteHasta != nil {
		hasta = fecha(errs, "vigenteHasta", *j.VigenteHasta)
	}
	if err := errs.Err(); err != nil {
		escribirError(w, r, err)
		return
	}
	t, err := h.org.CerrarVigenciaTasa(r.Context(), actor(r), id, version, hasta)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	escribirJSON(w, r, http.StatusOK, t.Version, aplicacion.VistaTasa(t))
}

// modulosJSON = ModulosDatos del contrato: los cinco obligatorios.
type modulosJSON struct {
	Inventario             *bool `json:"inventario"`
	Caja                   *bool `json:"caja"`
	Compras                *bool `json:"compras"`
	Promociones            *bool `json:"promociones"`
	FacturacionElectronica *bool `json:"facturacionElectronica"`
}

// PUT /modulos (H-ORG-05).
func (h handlers) modificarModulos(w http.ResponseWriter, r *http.Request) {
	version, err := leerIfMatch(r)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	var j modulosJSON
	if err := leerJSON(w, r, &j); err != nil {
		escribirError(w, r, err)
		return
	}
	errs := dominio.Errores{}
	obligatorios(errs, map[string]bool{
		"inventario": j.Inventario == nil, "caja": j.Caja == nil, "compras": j.Compras == nil,
		"promociones": j.Promociones == nil, "facturacionElectronica": j.FacturacionElectronica == nil,
	})
	if err := errs.Err(); err != nil {
		escribirError(w, r, err)
		return
	}
	m, err := h.org.ModificarModulos(r.Context(), actor(r), version, dominio.EstadoModulos{
		Inventario: *j.Inventario, Caja: *j.Caja, Compras: *j.Compras, Promociones: *j.Promociones,
		FacturacionElectronica: *j.FacturacionElectronica,
	})
	if err != nil {
		escribirError(w, r, err)
		return
	}
	escribirJSON(w, r, http.StatusOK, m.Version, aplicacion.VistaModulos(m))
}

// preferenciasJSON = PreferenciasDatos del contrato: todas obligatorias.
type preferenciasJSON struct {
	ImpresionCopias      *int    `json:"impresionCopias"`
	ImpresionVistaPrevia *bool   `json:"impresionVistaPrevia"`
	ImpresionFormato     *string `json:"impresionFormato"`
	MfaObligatorioAdmins *bool   `json:"mfaObligatorioAdmins"`
	MonedaPredeterminada *string `json:"monedaPredeterminada"`
}

// PUT /preferencias (H-ORG-06).
func (h handlers) modificarPreferencias(w http.ResponseWriter, r *http.Request) {
	version, err := leerIfMatch(r)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	var j preferenciasJSON
	if err := leerJSON(w, r, &j); err != nil {
		escribirError(w, r, err)
		return
	}
	errs := dominio.Errores{}
	obligatorios(errs, map[string]bool{
		"impresionCopias": j.ImpresionCopias == nil, "impresionVistaPrevia": j.ImpresionVistaPrevia == nil,
		"impresionFormato": j.ImpresionFormato == nil, "mfaObligatorioAdmins": j.MfaObligatorioAdmins == nil,
		"monedaPredeterminada": j.MonedaPredeterminada == nil,
	})
	if err := errs.Err(); err != nil {
		escribirError(w, r, err)
		return
	}
	p, err := h.org.ModificarPreferencias(r.Context(), actor(r), version, dominio.DatosPreferencias{
		ImpresionCopias: *j.ImpresionCopias, ImpresionVistaPrevia: *j.ImpresionVistaPrevia,
		ImpresionFormato: *j.ImpresionFormato, MfaObligatorioAdmins: *j.MfaObligatorioAdmins,
		MonedaPredeterminada: *j.MonedaPredeterminada,
	})
	if err != nil {
		escribirError(w, r, err)
		return
	}
	escribirJSON(w, r, http.StatusOK, p.Version, aplicacion.VistaPreferencias(p))
}
