# Guide d'intégration rapide - Managed Validating Webhooks

Ce guide explique comment intégrer la nouvelle fonctionnalité dans Clusternet.

## 1. Déployer le CRD

```bash
kubectl apply -f manifests/crds/clusters.clusternet.io_managedvalidatingwebhookconfigurations.yaml
```

## 2. Intégration dans l'Agent

Modifiez `/home/guilhem/sources/clusternet/pkg/agent/agent.go` :

### 2.1 Ajouter les imports

```go
import (
    // ... imports existants ...
    agentwebhook "github.com/clusternet/clusternet/pkg/agent/webhook"
)
```

### 2.2 Ajouter le serveur webhook dans la structure Agent

```go
type Agent struct {
    // ... champs existants ...
    
    // webhookServer handles incoming webhook requests from the child cluster
    webhookServer *agentwebhook.Server
}
```

### 2.3 Dans la fonction Run(), après l'initialisation du deployer

```go
func (agent *Agent) Run(ctx context.Context) error {
    // ... code existant jusqu'à la création du deployer ...
    
    // Initialize webhook server if enabled
    if agent.agentOptions.WebhookServerPort > 0 {
        klog.Infof("Initializing webhook server on port %d", agent.agentOptions.WebhookServerPort)
        
        agent.webhookServer = agentwebhook.NewServer(
            agent.agentOptions.WebhookServerPort,
            *agent.ClusterID,
            *agent.DedicatedNamespace,
            parentDedicatedKubeConfigClientSet,
        )
        
        // Start webhook server
        go func() {
            certFile := agent.agentOptions.WebhookCertFile
            keyFile := agent.agentOptions.WebhookKeyFile
            
            if err := agent.webhookServer.Start(ctx, certFile, keyFile); err != nil {
                klog.Errorf("Failed to start webhook server: %v", err)
            }
        }()
        
        // Get cluster labels for matching webhook configurations
        clusterLabels, err := agentwebhook.GetManagedClusterLabels(
            clusternetInformerFactory.Clusters().V1beta1().ManagedClusters().Lister(),
            string(*agent.ClusterID),
        )
        if err != nil {
            klog.Warningf("Failed to get cluster labels: %v", err)
            clusterLabels = make(map[string]string)
        }
        
        // Create webhook controller
        webhookController, err := agentwebhook.NewController(
            clusternetClient,
            clusternetInformerFactory.Clusters().V1beta1().ManagedValidatingWebhookConfigurations(),
            clusternetInformerFactory.Clusters().V1beta1().ManagedClusters(),
            agent.webhookServer,
            clusterLabels,
        )
        if err != nil {
            klog.Errorf("Failed to create webhook controller: %v", err)
        } else {
            go webhookController.Run(2, ctx)
        }
    }
    
    // ... reste du code existant ...
}
```

### 2.4 Ajouter les options dans options/options.go

```go
type AgentOptions struct {
    // ... champs existants ...
    
    // WebhookServerPort is the port for the webhook server (0 to disable)
    WebhookServerPort int32
    
    // WebhookCertFile is the path to the webhook server certificate
    WebhookCertFile string
    
    // WebhookKeyFile is the path to the webhook server private key
    WebhookKeyFile string
}

func (o *AgentOptions) AddFlags(fs *pflag.FlagSet) {
    // ... flags existants ...
    
    fs.Int32Var(&o.WebhookServerPort, "webhook-port", 6443,
        "Port for the webhook server (set to 0 to disable managed webhooks)")
    fs.StringVar(&o.WebhookCertFile, "webhook-cert-file", "",
        "Path to the webhook server certificate file")
    fs.StringVar(&o.WebhookKeyFile, "webhook-key-file", "",
        "Path to the webhook server private key file")
}
```

## 3. Intégration dans le Hub

Modifiez `/home/guilhem/sources/clusternet/pkg/hub/hub.go` :

### 3.1 Ajouter les imports

```go
import (
    // ... imports existants ...
    hubwebhook "github.com/clusternet/clusternet/pkg/hub/webhook"
    webhookcontroller "github.com/clusternet/clusternet/pkg/controllers/clusters/webhook"
)
```

### 3.2 Ajouter le handler webhook dans la structure

```go
type Hub struct {
    // ... champs existants ...
    
    // webhookHandler handles webhook validation requests from agents
    webhookHandler *hubwebhook.HubHandler
}
```

### 3.3 Dans la fonction Run(), initialiser le handler et le contrôleur

```go
func (h *Hub) Run(ctx context.Context) error {
    // ... code existant ...
    
    // Initialize webhook handler
    h.webhookHandler = hubwebhook.NewHubHandler(clusternetClient)
    
    // Register custom validators here (optional)
    // h.webhookHandler.RegisterValidator("my-webhook", myValidatorFunc)
    
    // Install webhook routes on the existing HTTP server/mux
    // Vous devrez adapter ceci selon votre architecture de serveur HTTP
    // Si vous avez un mux existant:
    // h.webhookHandler.InstallRoutes(mux)
    
    // Create webhook controller
    webhookController, err := webhookcontroller.NewHubController(
        clusternetClient,
        clusternetInformerFactory.Clusters().V1beta1().ManagedValidatingWebhookConfigurations(),
        clusternetInformerFactory.Clusters().V1beta1().ManagedClusters(),
        h.webhookHandler,
    )
    if err != nil {
        return fmt.Errorf("failed to create webhook controller: %v", err)
    }
    
    go webhookController.Run(2, ctx)
    
    // ... reste du code existant ...
}
```

### 3.4 Exposer les routes webhook

Dans le hub API server (`pkg/hub/apiserver/apiserver.go`), ajoutez les routes webhook.
Vous devrez probablement créer un nouveau endpoint ou l'ajouter au serveur HTTP existant.

Option A - Si vous utilisez le GenericAPIServer:

```go
func (c completedConfig) New(...) (*HubAPIServer, error) {
    // ... code existant ...
    
    // Add webhook handler routes
    webhookHandler := hubwebhook.NewHubHandler(clusternetClient)
    s.GenericAPIServer.Handler.NonGoRestfulMux.HandleFunc("/webhooks/", 
        webhookHandler.HandleWebhook)
    
    // ... reste du code ...
}
```

Option B - Si vous avez un serveur HTTP séparé, ajoutez simplement:

```go
mux.HandleFunc("/webhooks/", webhookHandler.HandleWebhook)
```

## 4. Générer les certificats TLS pour le webhook (Agent)

Sur chaque cluster managé, générez des certificats TLS pour le serveur webhook:

```bash
# Créer un certificat auto-signé (pour test)
openssl req -x509 -newkey rsa:4096 -nodes \
  -keyout webhook-key.pem \
  -out webhook-cert.pem \
  -days 365 \
  -subj "/CN=clusternet-webhook-server"

# Créer un secret Kubernetes
kubectl create secret tls clusternet-webhook-certs \
  --cert=webhook-cert.pem \
  --key=webhook-key.pem \
  -n clusternet-system

# Monter le secret dans le pod de l'agent
# Ajoutez dans le deployment de l'agent:
#   volumeMounts:
#   - name: webhook-certs
#     mountPath: /etc/webhook/certs
#     readOnly: true
#   volumes:
#   - name: webhook-certs
#     secret:
#       secretName: clusternet-webhook-certs

# Passer les flags à l'agent:
# --webhook-cert-file=/etc/webhook/certs/tls.crt
# --webhook-key-file=/etc/webhook/certs/tls.key
```

## 5. Créer un ValidatingWebhookConfiguration dans le cluster managé

Une fois le webhook configuré, créez un `ValidatingWebhookConfiguration` Kubernetes standard:

```yaml
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingWebhookConfiguration
metadata:
  name: clusternet-managed-webhooks
webhooks:
- name: validate-pods.clusternet.io
  clientConfig:
    # Pointe vers le service de l'agent ou directement vers le pod
    service:
      name: clusternet-agent
      namespace: clusternet-system
      path: /validate/validate-pod-security
    caBundle: <BASE64_ENCODED_CA_CERT>
  rules:
  - operations: ["CREATE", "UPDATE"]
    apiGroups: [""]
    apiVersions: ["v1"]
    resources: ["pods"]
  admissionReviewVersions: ["v1"]
  sideEffects: None
  failurePolicy: Fail
  timeoutSeconds: 10
```

## 6. Test

### 6.1 Créer une configuration de webhook dans le hub

```bash
kubectl apply -f examples/managed-webhook/webhook-examples.yaml
```

### 6.2 Vérifier que le webhook est actif

```bash
# Voir le status
kubectl get mvwc -A
kubectl describe mvwc validate-production-pods -n clusternet-system

# Vérifier les logs de l'agent
kubectl logs -n clusternet-system -l app=clusternet-agent -f
```

### 6.3 Tester la validation

Dans le cluster managé, essayez de créer un pod qui devrait être rejeté:

```bash
# Si vous utilisez le validateur d'exemple (resource limits)
kubectl run test-pod --image=nginx
# Devrait être rejeté si le pod n'a pas de limites de ressources définies
```

## 7. Vérification

```bash
# Hub: Vérifier que le CRD est installé
kubectl get crd managedvalidatingwebhookconfigurations.clusters.clusternet.io

# Hub: Lister les webhooks
kubectl get mvwc -A

# Agent: Vérifier que le serveur webhook écoute
# Dans le pod de l'agent:
netstat -tlnp | grep 6443

# Agent: Vérifier les logs
kubectl logs -n clusternet-system <agent-pod> | grep webhook

# Cluster managé: Vérifier le ValidatingWebhookConfiguration
kubectl get validatingwebhookconfigurations
```

## Troubleshooting

### Le webhook ne répond pas

1. Vérifier que le serveur webhook est démarré dans l'agent:
```bash
kubectl logs -n clusternet-system <agent-pod> | grep "Starting webhook server"
```

2. Vérifier que le port est ouvert:
```bash
kubectl exec -n clusternet-system <agent-pod> -- netstat -tlnp | grep 6443
```

3. Vérifier les certificats TLS:
```bash
kubectl get secret clusternet-webhook-certs -n clusternet-system
```

### Le webhook rejette toutes les requêtes

1. Vérifier les logs du hub pour voir si les requêtes arrivent:
```bash
kubectl logs -n clusternet-system <hub-pod> | grep webhook
```

2. Vérifier la connectivité websocket agent<->hub:
```bash
kubectl logs -n clusternet-system <agent-pod> | grep "socket\|websocket"
```

### Le clusterSelector ne fonctionne pas

1. Vérifier les labels du ManagedCluster:
```bash
kubectl get managedcluster <cluster-name> -o jsonpath='{.metadata.labels}'
```

2. Vérifier le selector dans la configuration:
```bash
kubectl get mvwc <webhook-name> -o jsonpath='{.spec.clusterSelector}'
```

## Notes

- Le port par défaut 6443 peut nécessiter des privilèges root ou CAP_NET_BIND_SERVICE
- Utilisez un port > 1024 (ex: 8443) pour éviter les problèmes de permissions
- Les certificats doivent être renouvelés avant expiration
- Surveillez la latence des webhooks pour éviter les timeouts
- Implémentez des validateurs qui répondent rapidement (< 1 seconde recommandé)
