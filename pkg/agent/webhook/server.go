/*
Copyright 2024 The Clusternet Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package webhook

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/klog/v2"

	proxies "github.com/clusternet/clusternet/pkg/apis/proxies/v1alpha1"
)

var (
	scheme = runtime.NewScheme()
	codecs = serializer.NewCodecFactory(scheme)
)

func init() {
	_ = admissionv1.AddToScheme(scheme)
}

// Server is a webhook server that listens on the agent and forwards admission requests
// to the hub for validation
type Server struct {
	// port is the port on which the webhook server listens
	port int32

	// clusterID is the unique identifier for this cluster
	clusterID types.UID

	// dedicated namespace in parent cluster for current child cluster
	dedicatedNamespace string

	// httpServer is the underlying HTTP server
	httpServer *http.Server

	// handlers maps webhook names to their configurations
	handlers map[string]*WebhookHandler
	mu       sync.RWMutex

	// parentClient is the client to communicate with the parent cluster hub
	parentClient kubernetes.Interface
}

// WebhookHandler contains the configuration for a specific webhook
type WebhookHandler struct {
	Name string
	// hubEndpoint is the endpoint on the hub where this webhook should be forwarded
	HubEndpoint string
}

// NewServer creates a new webhook server
func NewServer(port int32, clusterID types.UID, dedicatedNamespace string, parentClient kubernetes.Interface) *Server {
	return &Server{
		port:               port,
		clusterID:          clusterID,
		dedicatedNamespace: dedicatedNamespace,
		handlers:           make(map[string]*WebhookHandler),
		parentClient:       parentClient,
	}
}

// RegisterWebhook registers a webhook with the server
func (s *Server) RegisterWebhook(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Construct the hub endpoint path
	// The hub will expose endpoints at /webhooks/<namespace>/<webhook-name>
	hubEndpoint := path.Join("/webhooks", s.dedicatedNamespace, name)

	s.handlers[name] = &WebhookHandler{
		Name:        name,
		HubEndpoint: hubEndpoint,
	}
	klog.Infof("Registered webhook %q -> hub endpoint %q", name, hubEndpoint)
	return nil
}

// UnregisterWebhook removes a webhook from the server
func (s *Server) UnregisterWebhook(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.handlers, name)
	klog.Infof("Unregistered webhook %q", name)
}

// Start starts the webhook server
func (s *Server) Start(ctx context.Context, certFile, keyFile string) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/validate/", s.handleValidate)
	mux.HandleFunc("/healthz", s.handleHealthz)
	mux.HandleFunc("/readyz", s.handleReadyz)

	s.httpServer = &http.Server{
		Addr:              fmt.Sprintf(":%d", s.port),
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	// Configure TLS if certificates are provided
	if certFile != "" && keyFile != "" {
		cert, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			return fmt.Errorf("failed to load TLS certificates: %v", err)
		}
		s.httpServer.TLSConfig = &tls.Config{
			Certificates: []tls.Certificate{cert},
			MinVersion:   tls.VersionTLS12,
		}
	}

	klog.Infof("Starting webhook server on port %d", s.port)

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := s.httpServer.Shutdown(shutdownCtx); err != nil {
			klog.Errorf("Failed to shutdown webhook server: %v", err)
		}
	}()

	if s.httpServer.TLSConfig != nil {
		return s.httpServer.ListenAndServeTLS("", "")
	}
	return s.httpServer.ListenAndServe()
}

// handleValidate handles incoming webhook validation requests
func (s *Server) handleValidate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Extract webhook name from path: /validate/<webhook-name>
	webhookName := strings.TrimPrefix(r.URL.Path, "/validate/")
	if webhookName == "" {
		klog.Error("Empty webhook name in request")
		http.Error(w, "Webhook name is required", http.StatusBadRequest)
		return
	}

	// Read request body
	body, err := io.ReadAll(r.Body)
	if err != nil {
		klog.Errorf("Failed to read request body: %v", err)
		http.Error(w, "Failed to read request", http.StatusBadRequest)
		return
	}
	defer r.Body.Close()

	// Parse AdmissionReview
	var admissionReview admissionv1.AdmissionReview
	if err := json.Unmarshal(body, &admissionReview); err != nil {
		klog.Errorf("Failed to parse admission review: %v", err)
		http.Error(w, "Invalid admission review", http.StatusBadRequest)
		return
	}

	// Check if webhook is registered
	s.mu.RLock()
	handler, exists := s.handlers[webhookName]
	s.mu.RUnlock()

	if !exists {
		klog.Errorf("Webhook %q not found", webhookName)
		// Return a denied response instead of error
		response := &admissionv1.AdmissionResponse{
			UID:     admissionReview.Request.UID,
			Allowed: false,
			Result: &metav1.Status{
				Message: fmt.Sprintf("webhook %q not found", webhookName),
			},
		}
		s.writeResponse(w, &admissionReview, response)
		return
	}

	// Forward to hub
	resp, err := s.forwardToHub(handler.HubEndpoint, body)
	if err != nil {
		klog.Errorf("Failed to forward to hub: %v", err)
		// Return a failure response based on the failure policy
		response := &admissionv1.AdmissionResponse{
			UID:     admissionReview.Request.UID,
			Allowed: false,
			Result: &metav1.Status{
				Message: fmt.Sprintf("failed to forward request to hub: %v", err),
			},
		}
		s.writeResponse(w, &admissionReview, response)
		return
	}

	// Write the response from hub
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(resp); err != nil {
		klog.Errorf("Failed to write response: %v", err)
	}
}

// forwardToHub forwards the admission request to the hub via the socket proxy
func (s *Server) forwardToHub(hubEndpoint string, body []byte) ([]byte, error) {
	// Construct the URL to access the hub through the socket proxy
	// Format: /apis/proxies.clusternet.io/v1alpha1/sockets/<cluster-id>/proxy/https/localhost/<hubEndpoint>
	proxyURL := fmt.Sprintf("/apis/%s/sockets/%s/proxy/https/localhost%s",
		proxies.SchemeGroupVersion.String(),
		s.clusterID,
		hubEndpoint,
	)

	// Create the request to the hub
	req, err := http.NewRequest(http.MethodPost, proxyURL, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")

	// Use the parent client's REST client to make the request
	restClient := s.parentClient.CoreV1().RESTClient()
	result := restClient.Verb("POST").
		AbsPath(proxyURL).
		Body(body).
		SetHeader("Content-Type", "application/json").
		Do(context.TODO())

	if result.Error() != nil {
		return nil, fmt.Errorf("failed to forward request: %v", result.Error())
	}

	return result.Raw()
}

// writeResponse writes an AdmissionReview response
func (s *Server) writeResponse(w http.ResponseWriter, review *admissionv1.AdmissionReview, response *admissionv1.AdmissionResponse) {
	review.Response = response
	respBytes, err := json.Marshal(review)
	if err != nil {
		klog.Errorf("Failed to marshal response: %v", err)
		http.Error(w, "Failed to create response", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(respBytes); err != nil {
		klog.Errorf("Failed to write response: %v", err)
	}
}

// handleHealthz handles health check requests
func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write([]byte("ok")); err != nil {
		klog.Errorf("Failed to write healthz response: %v", err)
	}
}

// handleReadyz handles readiness check requests
func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	handlerCount := len(s.handlers)
	s.mu.RUnlock()

	w.WriteHeader(http.StatusOK)
	if _, err := w.Write([]byte(fmt.Sprintf("ready: %d webhooks registered", handlerCount))); err != nil {
		klog.Errorf("Failed to write readyz response: %v", err)
	}
}
