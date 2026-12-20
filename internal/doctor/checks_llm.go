package doctor

import (
	"context"
	"strings"
)

// checkLLMPorts probes the ports local model servers listen on: Ollama,
// llama.cpp and LM Studio.
func checkLLMPorts(ctx context.Context, env *Env) result {
	res := newResult("llm-ports")
	endpoints := env.discoverLLM(ctx)
	if len(endpoints) == 0 {
		res.detail("probed", []string{"127.0.0.1:11434", "127.0.0.1:8080", "127.0.0.1:1234"})
		return res.finish(StatusWarn, "no local model server answered on 11434, 8080 or 1234").
			withFix("ollama serve  # or start llama.cpp / LM Studio")
	}
	urls := make([]string, 0, len(endpoints))
	models := 0
	for _, ep := range endpoints {
		urls = append(urls, ep.BaseURL)
		models += len(ep.Models)
	}
	res.detail("endpoints", urls)
	res.detail("models", models)
	return res.finish(StatusOK, "%d local model server(s) on %s", len(endpoints), strings.Join(urls, ", "))
}
