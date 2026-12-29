package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSecretStoreCommands(t *testing.T) {
	for command, want := range map[string]bool{
		// Options before and between the words of a call.
		`kubectl -n prod get secret app -o jsonpath='{.data.password}' | base64 -d`: true,
		"kubectl --context=prod get secrets app -o yaml":                            true,
		"kubectl get -n prod secret/app -o yaml":                                    true,
		"kubectl get deploy,secret -o yaml":                                         true,
		"kubectl \\\n  -n prod \\\n  get secret app":                                true,
		`kubectl -n "my space" get secret app`:                                      true,
		"/usr/local/bin/kubectl -n prod get secret app":                             true,
		"sudo k3s kubectl -n prod get secret app":                                   true,
		"KUBECONFIG=/w/k kubectl -n prod get secret app":                            true,
		`ssh host "kubectl -n prod get secret app"`:                                 true,
		`v=$(oc -n prod get secret app)`:                                            true,
		"aws --profile prod secretsmanager get-secret-value --secret-id x":          true,
		"aws --region us-east-1 ssm get-parameter --name /x --with-decryption":      true,
		"aws ssm --region us-east-1 get-parameters-by-path --path /x":               true,
		"op --account work item get x --reveal":                                     true,
		"op item --account work get x":                                              true,
		"sops --input-type yaml -d x.enc":                                           true,
		"security -q find-generic-password -w -s x":                                 true,
		"docker compose -f prod.yml config":                                         true,
		"docker --context prod inspect web":                                         true,
		"docker-compose -f prod.yml config":                                         true,
		"vault kv -mount=secret get app":                                            true,
		"gh --hostname git.example.com auth token":                                  true,

		// Stores that were not known.
		"gcloud --project x secrets versions access latest --secret=x":         true,
		"az keyvault secret show --name x --vault-name v --query value -o tsv": true,
		"az storage account keys list -n x":                                    true,
		"terraform output -raw db_password":                                    true,
		"terraform -chdir=infra output -json":                                  true,
		"tofu state pull":                                                      true,
		"ansible-vault view vault.yml":                                         true,
		"pulumi -s prod config get dbPassword":                                 true,
		"pulumi stack output --show-secrets":                                   true,
		"heroku config:get REGION -a app":                                      true,
		"heroku config":                                                        true,
		"fly auth token":                                                       true,
		"fly -a app tokens create deploy":                                      true,
		"gopass show -o web/x":                                                 true,
		"lpass show --password x":                                              true,
		"pass web/x":                                                           true,
		"pass -c web/x":                                                        true,
		"keyring get svc me":                                                   true,
		"railway variables":                                                    true,
		"doppler -p x secrets":                                                 true,
		"npm config get //registry.npmjs.org/:_authToken":                      true,
		"git config --get github.token":                                        true,
		"podman inspect web":                                                   true,
		"docker container inspect web":                                         true,
		"docker compose --profile x config":                                    true,

		// Files that hold secrets.
		"cat .env*":                          true,
		"cat .env.*":                         true,
		"cat .en*":                           true,
		"cat .env{,.local}":                  true,
		"cat .env-prod":                      true,
		"cat .env_prod":                      true,
		"cat /run/secrets/db":                true,
		"docker exec web cat /run/secrets/x": true,
		"cat .secrets/db":                    true,
		"cat ~/.config/app/token":            true,
		"head -c 40 /var/lib/app/api-token":  true,
		"cat token.txt":                      true,
		`echo "$(<token.txt)"`:               true,
		"cat ~/.anthropic/api_key":           true,
		"cat password":                       true,
		`type C:\app\token`:                  true,
		"cat terraform.tfstate":              true,
		"cat ~/.ssh/id_ed25519*":             true,

		"cat < token":                        true,
		`echo "$(<token)"`:                   true,
		"T=$(</run/x/token); echo $T":        true,
		"aws eks get-token --cluster-name x": true,
		"kubectl config view --raw":          true,
		"helm get values app":                true,
		"gopass web/shop":                    true,
		"sed -n 1p token":                    true,
		"terraform -no-color output":         true,

		// The same words where they print no secret.
		"sed 's/password/secret/' main.go":          false,
		"sed -i 's/old/token/' main.go":             false,
		"awk '/password/' main.go":                  false,
		"cat src/token/*":                           false,
		"docker logs secret":                        false,
		"docker build -t secret .":                  false,
		"docker run --rm secret ls":                 false,
		"terraform plan -out output":                false,
		"rg terraform output":                       false,
		"grep -n type internal/token":               false,
		"git diff config internal/token":            false,
		"kubectl get externalsecrets":               false,
		"kubectl get pod my-secret":                 false,
		"cat .env_test.go":                          false,
		"kubectl -n prod get pods":                  false,
		"kubectl get pods -n secrets":               false,
		"kubectl get pods -l app=secret":            false,
		"kubectl apply -f secret.md":                false,
		"aws --profile prod s3 ls":                  false,
		"aws ssm start-session --target x":          false,
		"gcloud secrets list":                       false,
		"az group show -n x":                        false,
		"az keyvault list":                          false,
		"terraform plan":                            false,
		"terraform fmt output.tf":                   false,
		"docker compose -f x.yml ps":                false,
		"docker compose up web":                     false,
		"fly status":                                false,
		"fly deploy -a token":                       false,
		"heroku ps":                                 false,
		"npm config get registry":                   false,
		"npm test":                                  false,
		"git config user.name":                      false,
		"git commit -m token":                       false,
		"pass ls":                                   false,
		"make pass":                                 false,
		"op --version":                              false,
		"k6 run get.js":                             false,
		"grep -rn token src":                        false,
		"go test ./internal/token":                  false,
		"cat token.go":                              false,
		"cat internal/token/token_test.go":          false,
		"cat environment.md":                        false,
		"cat env.go":                                false,
		"ls tokens":                                 false,
		"ls -la .environments":                      false,
		"cat docs/secrets.md":                       false,
		"./token":                                   false,
		"vault status":                              false,
		"systemd-run ls":                            false,
		"rg 'password' -g '*.go'":                   false,
		"cargo run -- token":                        false,
		"echo done | head -1":                       false,
		"find . -name '*.go' | xargs grep password": false,
	} {
		if got := revealingCommand(command); got != want {
			t.Errorf("revealingCommand(%q) = %v, want %v", command, got, want)
		}
	}
}

func TestStoredSecretsAreWithheld(t *testing.T) {
	quoted := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	run := func(command string) string {
		return `{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","runCommand":{"commandLine":` + quoted(command) + `,"combinedOutput":{"full":"` + hiddenWord + `"}}}`
	}
	view := func(path string) string {
		return `{"type":"CORTEX_STEP_TYPE_VIEW_FILE","viewFile":{"absolutePathUri":` + quoted(path) + `,"content":"` + hiddenWord + `"}}`
	}
	for name, c := range map[string]struct {
		step   string
		hidden bool
	}{
		"store":        {run("kubectl -n prod get secret app"), true},
		"glob":         {run("cat .env*"), true},
		"bare file":    {view("file:///w/config/token"), true},
		"encoded name": {view("file:///w/config/api%5Fkey"), true},
		"run secrets":  {view("file:///run/secrets/db"), true},
		"windows":      {view(`C:\w\token`), true},
		"source file":  {view("file:///w/internal/token/token.go"), false},
		"words":        {`{"type":"CORTEX_STEP_TYPE_MCP_TOOL","mcpTool":{"toolCall":{"argumentsJson":"{\"command\":[\"kubectl\",\"-n\",\"p\",\"get\",\"secret\"]}"},"resultString":"` + hiddenWord + `"}}`, true},
		"folder":       {`{"type":"CORTEX_STEP_TYPE_GENERIC","metadata":{"toolCall":{"name":"list_dir","argumentsJson":"{\"DirectoryPath\":\"/w/internal/token\"}"}},"generic":{"result":{"result":"` + hiddenWord + `"}}}`, false},
	} {
		text := transcript{steps: []json.RawMessage{json.RawMessage(c.step)}}.markdown(0)
		if strings.Contains(text, hiddenWord) == c.hidden {
			t.Errorf("%s: hidden is not %v: %s", name, c.hidden, text)
		}
	}
}
