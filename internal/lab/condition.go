package lab

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"
)

// ConditionHistory describes a condition and the runs that used it.
type ConditionHistory struct {
	Condition   string    `json:"condicao"`
	Count       int       `json:"contagem"`
	LastDate    time.Time `json:"ultima_data"`
	Description string    `json:"descricao"`
}

func (l *Lab) conditionSignature(p Params, db string) string {
	p.Normalize(db)
	p.Scenarios = append([]string{}, p.Scenarios...)
	p.Levels = append([]int{}, p.Levels...)
	sort.Strings(p.Scenarios)
	sort.Ints(p.Levels)
	if p.Warmup == "" {
		p.Warmup = "frio"
	}
	// escada is how runs worked before profiles existed: keeps their signature.
	if p.Profile == ProfileStairs {
		p.Profile = ""
	}
	// The first line of meminfo has the exact total, without the rounding
	// used when displaying the report.
	memory := "?"
	if b, err := os.ReadFile("/proc/meminfo"); err == nil {
		memory = strings.TrimSpace(strings.SplitN(string(b), "\n", 2)[0])
	}
	condition := struct {
		Params struct {
			Params
			Targets *Targets `json:"metas,omitempty"`
		} `json:"parametros"`
		Runtime       string `json:"runtime"`
		K6            string `json:"k6"`
		TargetCPUs    string `json:"cpus_alvo"`
		GeneratorCPUs string `json:"cpus_gerador"`
		Host          string `json:"host"`
		Cores         int    `json:"nucleos"`
		Memory        string `json:"memoria"`
	}{Runtime: l.runtimeVersion, K6: l.Config.K6Image, TargetCPUs: l.Config.TargetCPUs, GeneratorCPUs: l.Config.GeneratorCPUs, Host: hostname(), Cores: runtime.NumCPU(), Memory: memory}
	condition.Params.Params = p
	b, _ := json.Marshal(condition) // Fields contain only serializable types.
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// backfillConditions also populates the indexed column for legacy imports.
func (l *Lab) backfillConditions() error {
	rows, err := l.DB.DB.Query("SELECT dados FROM execucoes WHERE condicao = ''")
	if err != nil {
		return err
	}
	var runs []*Run
	for rows.Next() {
		var b []byte
		if err = rows.Scan(&b); err != nil {
			rows.Close()
			return err
		}
		var e Run
		if err = json.Unmarshal(b, &e); err != nil {
			rows.Close()
			return err
		}
		if e.Condition == "" {
			e.Condition = l.conditionSignature(e.Params, e.DB)
		}
		runs = append(runs, &e)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, e := range runs {
		b, err := json.Marshal(e)
		if err != nil {
			return err
		}
		if err = l.DB.SaveRun(b); err != nil {
			return err
		}
	}
	return nil
}

// A run belongs to a project through its upload's repository ID, never its
// display name. An older upload without that field can still be identified by
// the exact upload ID recorded by the project. A recreated project cannot
// claim uploads from a prior project that used the same ID.
const projectRunLink = ` JOIN envios v ON v.id=e.envio
	JOIN projetos p ON v.criado_em>=p.criado_em AND (
		json_extract(v.dados,'$.repositorio')=p.id OR
		(COALESCE(json_extract(v.dados,'$.repositorio'),'')='' AND json_extract(p.dados,'$.envio')=v.id
			AND NOT EXISTS (SELECT 1 FROM projetos q WHERE q.id<>p.id AND v.criado_em>=q.criado_em
				AND json_extract(q.dados,'$.envio')=v.id))
	)`

// RunProjectID returns the confirmed project ID, or an empty ID for unlinked runs.
func (l *Lab) RunProjectID(run string) (string, error) {
	var id string
	err := l.DB.DB.QueryRow(`SELECT p.id FROM execucoes e`+projectRunLink+` WHERE e.id=?`, run).Scan(&id)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return id, err
}

// ProjectRuns returns all runs linked to the project, from newest to oldest.
func (l *Lab) ProjectRuns(project string) ([]*Run, error) {
	return l.projectRuns(project, "", false)
}

// ProjectCompletedRuns returns only completed runs linked to the project.
func (l *Lab) ProjectCompletedRuns(project string) ([]*Run, error) {
	return l.projectRuns(project, "", true)
}

func (l *Lab) projectRuns(project, condition string, completedOnly bool) ([]*Run, error) {
	if _, err := l.LoadProject(project); err != nil {
		return nil, err
	}
	query := `SELECT json_set(e.dados,'$.usuario_id',COALESCE(e.usuario_id,0)) FROM execucoes e` + projectRunLink + ` WHERE p.id=?`
	args := []any{project}
	if condition != "" {
		query += " AND e.condicao=?"
		args = append(args, condition)
	}
	if completedOnly {
		query += " AND e.status=?"
		args = append(args, StatusDone)
	}
	query += " ORDER BY e.criada_em DESC, e.id DESC"
	rows, err := l.DB.DB.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []*Run{}
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		var e Run
		if err := json.Unmarshal(b, &e); err != nil {
			return nil, err
		}
		e.Params.Normalize(e.DB)
		list = append(list, &e)
	}
	return list, rows.Err()
}

func conditionDescription(p Params) string {
	parts := []string{fmt.Sprintf("PHP %s (%s CPU / %s)", p.PHP, p.AppCPU, p.AppMem), p.DBName()}
	if p.Redis {
		parts = append(parts, p.RedisName())
	}
	parts = append(parts, strings.Join(p.Scenarios, ", "))
	if profile := p.LoadProfile(); profile != ProfileStairs {
		parts = append(parts, "perfil "+ProfileNames[profile])
	}
	if p.Situation != "" {
		parts = append(parts, "situação "+SituationNames[p.Situation])
	}
	return strings.Join(parts, " · ")
}

// ListConditions gathers all existing conditions, from newest to oldest.
func (l *Lab) ListConditions(project string) ([]ConditionHistory, error) {
	runs, err := l.projectRuns(project, "", false)
	if err != nil {
		return nil, err
	}
	list := []ConditionHistory{}
	indices := map[string]int{}
	for _, e := range runs {
		if i, ok := indices[e.Condition]; ok {
			list[i].Count++
			continue
		}
		indices[e.Condition] = len(list)
		list = append(list, ConditionHistory{Condition: e.Condition, Count: 1, LastDate: e.CreatedAt, Description: conditionDescription(e.Params)})
	}
	return list, nil
}

// ConditionHistory returns only completed runs, from newest to oldest.
func (l *Lab) ConditionHistory(project, condition string) ([]*Run, error) {
	if condition == "" {
		return []*Run{}, nil
	}
	return l.projectRuns(project, condition, true)
}

// ConditionBaseline returns an empty string when no valid baseline is set.
func (l *Lab) ConditionBaseline(project, condition string) (string, error) {
	var id string
	err := l.DB.DB.QueryRow(`SELECT e.id FROM referencias r JOIN execucoes e ON e.id=r.execucao`+
		projectRunLink+` WHERE p.id=r.projeto AND r.projeto=? AND r.condicao=? AND e.condicao=r.condicao AND e.status=?`,
		project, condition, StatusDone).Scan(&id)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return id, err
}

// SetBaseline only accepts a completed run matching the same condition and project.
func (l *Lab) SetBaseline(project, condition, run string, userID int64) error {
	if _, err := l.LoadProject(project); err != nil {
		return err
	}
	res, err := l.DB.DB.Exec(`INSERT INTO referencias(projeto,condicao,execucao,definida_por,definida_em)
		SELECT p.id,e.condicao,e.id,?,? FROM execucoes e`+projectRunLink+`
		WHERE p.id=? AND e.id=? AND e.condicao=? AND e.status=?
		ON CONFLICT(projeto,condicao) DO UPDATE SET execucao=excluded.execucao,definida_por=excluded.definida_por,definida_em=excluded.definida_em`,
		userID, time.Now().UTC().Format(time.RFC3339Nano), project, run, condition, StatusDone)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return os.ErrNotExist
	}
	return nil
}

func (l *Lab) RemoveBaseline(project, condition string) error {
	_, err := l.DB.DB.Exec("DELETE FROM referencias WHERE projeto=? AND condicao=?", project, condition)
	return err
}
