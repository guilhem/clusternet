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
	"context"
	"fmt"
	"reflect"
	"time"

	"github.com/dixudx/yacht"
	"k8s.io/apimachinery/pkg/api/errors"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/tools/cache"
	"k8s.io/klog/v2"

	clusterapi "github.com/clusternet/clusternet/pkg/apis/clusters/v1beta1"
	informers "github.com/clusternet/clusternet/pkg/generated/informers/externalversions/clusters/v1beta1"
	listers "github.com/clusternet/clusternet/pkg/generated/listers/clusters/v1beta1"
)

// controllerKind contains the schema.GroupVersionKind for this controller type.
var controllerKind = clusterapi.SchemeGroupVersion.WithKind("ManagedValidatingWebhookConfiguration")

// SyncHandlerFunc defines the function signature for webhook synchronization.
type SyncHandlerFunc func(*clusterapi.ManagedValidatingWebhookConfiguration) error

// Controller is responsible for watching ManagedValidatingWebhookConfiguration
// resources in the agent's dedicated namespace and configuring the webhook server.
type Controller struct {
	yachtController *yacht.Controller
	mvwcLister      listers.ManagedValidatingWebhookConfigurationLister
	webhookServer   *Server
	syncHandler     SyncHandlerFunc
	namespace       string
}

// NewController creates and initializes a new Controller for managing webhook configurations.
// The informer should be scoped to the dedicated namespace of this cluster in the parent cluster.
func NewController(
	namespace string,
	mvwcInformer informers.ManagedValidatingWebhookConfigurationInformer,
	webhookServer *Server,
) (*Controller, error) {
	c := &Controller{
		mvwcLister:    mvwcInformer.Lister(),
		webhookServer: webhookServer,
		namespace:     namespace,
	}

	// Set sync handler
	c.syncHandler = c.syncWebhookConfiguration

	// create a yacht controller for managed-validating-webhook-configurations
	yachtController := yacht.NewController("managed-validating-webhook-configurations").
		WithCacheSynced(
			mvwcInformer.Informer().HasSynced,
		).
		WithHandlerFunc(c.handle).
		WithEnqueueFilterFunc(func(oldObj, newObj interface{}) (bool, error) {
			// UPDATE: Decide whether discovery has reported a spec change.
			if oldObj != nil && newObj != nil {
				oldMvwc := oldObj.(*clusterapi.ManagedValidatingWebhookConfiguration)
				newMvwc := newObj.(*clusterapi.ManagedValidatingWebhookConfiguration)
				if newMvwc.DeletionTimestamp != nil {
					return true, nil
				}
				if reflect.DeepEqual(oldMvwc.Spec, newMvwc.Spec) {
					klog.V(4).Infof("no updates on the spec of ManagedValidatingWebhookConfiguration %s/%s, skipping syncing",
						oldMvwc.Namespace, oldMvwc.Name)
					return false, nil
				}
			}

			// ADD/DELETE/OTHER UPDATE
			return true, nil
		})

	// Manage the addition/update of ManagedValidatingWebhookConfiguration
	_, err := mvwcInformer.Informer().AddEventHandler(yachtController.DefaultResourceEventHandlerFuncs())
	if err != nil {
		return nil, err
	}

	c.yachtController = yachtController
	return c, nil
}

// Run starts the controller
func (c *Controller) Run(workers int, ctx context.Context) {
	c.yachtController.WithWorkers(workers).Run(ctx)
}

// handle processes a ManagedValidatingWebhookConfiguration
func (c *Controller) handle(obj interface{}) (requeueAfter *time.Duration, err error) {
	key := obj.(string)
	namespace, name, err := cache.SplitMetaNamespaceKey(key)
	if err != nil {
		utilruntime.HandleError(fmt.Errorf("invalid resource key: %s", key))
		return nil, nil
	}

	klog.V(4).Infof("start processing ManagedValidatingWebhookConfiguration %s", key)

	// Get the ManagedValidatingWebhookConfiguration resource
	mvwc, err := c.mvwcLister.ManagedValidatingWebhookConfigurations(namespace).Get(name)
	if errors.IsNotFound(err) {
		klog.V(2).Infof("ManagedValidatingWebhookConfiguration %s has been deleted", key)
		// Resource has been deleted - no need to unregister as the webhook server
		// will handle cleanup based on remaining active configurations
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	// Call the sync handler
	err = c.syncHandler(mvwc.DeepCopy())
	if err != nil {
		return nil, err
	}

	return nil, nil
}

// syncWebhookConfiguration is the main synchronization logic for webhook configurations.
// It handles registration, updates, and deletion of webhooks on the local webhook server.
func (c *Controller) syncWebhookConfiguration(mvwc *clusterapi.ManagedValidatingWebhookConfiguration) error {
	key := fmt.Sprintf("%s/%s", mvwc.Namespace, mvwc.Name)

	// Validate that this configuration is for the current namespace
	if mvwc.Namespace != c.namespace {
		klog.V(4).Infof("Ignoring ManagedValidatingWebhookConfiguration %s from different namespace (expected: %s, got: %s)",
			mvwc.Name, c.namespace, mvwc.Namespace)
		return nil
	}

	// Handle deletion
	if mvwc.DeletionTimestamp != nil {
		return c.unregisterWebhooks(mvwc)
	}

	// Register/update webhooks
	return c.registerWebhooks(mvwc, key)
}

// registerWebhooks registers all webhooks defined in the configuration.
func (c *Controller) registerWebhooks(mvwc *clusterapi.ManagedValidatingWebhookConfiguration, key string) error {
	if len(mvwc.Spec.Webhooks) == 0 {
		klog.V(4).Infof("No webhooks defined in ManagedValidatingWebhookConfiguration %s", key)
		return nil
	}

	klog.V(4).Infof("Registering %d webhooks for ManagedValidatingWebhookConfiguration %s",
		len(mvwc.Spec.Webhooks), key)

	for _, webhook := range mvwc.Spec.Webhooks {
		if webhook.Name == "" {
			klog.Warningf("Skipping webhook with empty name in ManagedValidatingWebhookConfiguration %s", key)
			continue
		}

		if err := c.webhookServer.RegisterWebhook(webhook.Name); err != nil {
			klog.Errorf("Failed to register webhook %s for configuration %s: %v", webhook.Name, key, err)
			return fmt.Errorf("failed to register webhook %s: %w", webhook.Name, err)
		}

		klog.V(4).Infof("Successfully registered webhook %s for configuration %s", webhook.Name, key)
	}

	klog.Infof("Successfully synced ManagedValidatingWebhookConfiguration %s with %d webhooks",
		key, len(mvwc.Spec.Webhooks))
	return nil
}

// unregisterWebhooks unregisters all webhooks for a deleted configuration.
func (c *Controller) unregisterWebhooks(mvwc *clusterapi.ManagedValidatingWebhookConfiguration) error {
	key := fmt.Sprintf("%s/%s", mvwc.Namespace, mvwc.Name)

	klog.V(4).Infof("Unregistering webhooks for deleted ManagedValidatingWebhookConfiguration %s", key)

	for _, webhook := range mvwc.Spec.Webhooks {
		if webhook.Name == "" {
			continue
		}

		c.webhookServer.UnregisterWebhook(webhook.Name)
		klog.V(4).Infof("Unregistered webhook %s for configuration %s", webhook.Name, key)
	}

	klog.Infof("Successfully unregistered webhooks for deleted ManagedValidatingWebhookConfiguration %s", key)
	return nil
}
